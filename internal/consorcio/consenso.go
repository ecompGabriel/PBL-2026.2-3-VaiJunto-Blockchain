package consorcio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"vaijunto/internal/config"
	"vaijunto/internal/ledger"
)

const (
	// TimeoutConsenso define o tempo limite das chamadas HTTP de consenso e sincronizacao do ledger.
	TimeoutConsenso = 2 * time.Second
)

var (
	// ErrQuorumInsuficiente indica que nao ha nos ativos suficientes para gravar blocos (modo somente leitura).
	ErrQuorumInsuficiente = errors.New("rede sem quorum minimo para escrita: operando em modo somente leitura")
	// ErrCadeiaLocalAdulterada indica que os blocos locais falharam na verificacao criptografica ou de estado.
	ErrCadeiaLocalAdulterada = errors.New("cadeia local adulterada ou corrompida")
)

// PropostaBlocoRequest envia um bloco candidato na Fase 1 (Prepare) do consenso.
type PropostaBlocoRequest struct {
	Bloco ledger.Bloco `json:"bloco"`
}

// VotoBlocoResponse representa a resposta de validacao de uma empresa parceira na votacao do bloco.
type VotoBlocoResponse struct {
	EmpresaID   string `json:"empresa_id"`
	Aprovado    bool   `json:"aprovado"`
	Motivo      string `json:"motivo,omitempty"`
	AlturaAtual int64  `json:"altura_atual"`
}

// ConfirmacaoBlocoRequest efetiva na Fase 2 (Commit) um bloco aprovado pelo quorum.
type ConfirmacaoBlocoRequest struct {
	HashBloco string        `json:"hash_bloco"`
	Bloco     *ledger.Bloco `json:"bloco,omitempty"`
}

// StatusLedgerResponse expoe o resumo de saude e altura do ledger de um no do consorcio.
type StatusLedgerResponse struct {
	EmpresaID          string `json:"empresa_id"`
	ChavePublica       string `json:"chave_publica"`
	Altura             int64  `json:"altura"`
	UltimoHash         string `json:"ultimo_hash"`
	TotalTransacoes    int    `json:"total_transacoes"`
	Integra            bool   `json:"integra"`
	ModoSomenteLeitura bool   `json:"modo_somente_leitura"`
}

// ResultadoConsenso resume o desfecho de uma rodada de proposta e confirmacao de bloco.
type ResultadoConsenso struct {
	BlocoConfirmado  ledger.Bloco `json:"bloco_confirmado"`
	VotosFavoraveis  int          `json:"votos_favoraveis"`
	QuorumNecessario int          `json:"quorum_necessario"`
	Participantes    []string     `json:"participantes"`
}

// MotorConsenso coordena a votacao de blocos em duas fases, o quorum de maioria
// e a ressincronizacao da blockchain entre as empresas do consorcio.
type MotorConsenso struct {
	muProposta  sync.Mutex
	muPendentes sync.Mutex
	muChaves    sync.RWMutex

	empresaID          string
	chavesEmpresa      ledger.ParChaves
	cadeia             *ledger.Cadeia
	parceiros          map[string]config.Parceiro
	chavesParceiros    map[string]string
	clienteHTTP        *http.Client
	propostasPendentes map[string]ledger.Bloco
}

// NovoMotorConsenso cria o coordenador de consenso do ledger conectado a cadeia local e aos parceiros.
func NovoMotorConsenso(
	empresaID string,
	chavesEmpresa ledger.ParChaves,
	cadeia *ledger.Cadeia,
	parceiros map[string]config.Parceiro,
	chavesParceiros map[string]string,
	clienteHTTP *http.Client,
) *MotorConsenso {
	if clienteHTTP == nil {
		clienteHTTP = &http.Client{
			Timeout: TimeoutConsenso,
		}
	}

	copiaParceiros := make(map[string]config.Parceiro, len(parceiros))
	for id, p := range parceiros {
		if id != empresaID {
			copiaParceiros[id] = p
		}
	}

	copiaChaves := make(map[string]string, len(chavesParceiros))
	for id, pub := range chavesParceiros {
		if strings.TrimSpace(pub) != "" {
			copiaChaves[id] = strings.TrimSpace(pub)
		}
	}
	if strings.TrimSpace(chavesEmpresa.ChavePublica) != "" {
		copiaChaves[empresaID] = strings.TrimSpace(chavesEmpresa.ChavePublica)
	}

	return &MotorConsenso{
		empresaID:          empresaID,
		chavesEmpresa:      chavesEmpresa,
		cadeia:             cadeia,
		parceiros:          copiaParceiros,
		chavesParceiros:    copiaChaves,
		clienteHTTP:        clienteHTTP,
		propostasPendentes: make(map[string]ledger.Bloco),
	}
}

// RegistrarChaveParceiro cadastra ou atualiza a chave publica de uma empresa parceira para validar blocos.
func (m *MotorConsenso) RegistrarChaveParceiro(empresaID string, chavePublica string) {
	empresaID = strings.TrimSpace(empresaID)
	chavePublica = strings.TrimSpace(chavePublica)
	if empresaID == "" || chavePublica == "" {
		return
	}
	m.muChaves.Lock()
	m.chavesParceiros[empresaID] = chavePublica
	m.muChaves.Unlock()
}

func (m *MotorConsenso) obterChaveParceiro(empresaID string) (string, bool) {
	m.muChaves.RLock()
	defer m.muChaves.RUnlock()
	pub, existe := m.chavesParceiros[empresaID]
	return pub, existe
}

// TotalNos retorna o numero total de servidores configurados no consorcio (este no + parceiros).
func (m *MotorConsenso) TotalNos() int {
	return 1 + len(m.parceiros)
}

// QuorumMinimo retorna a maioria simples necessaria para aprovar gravacoes na blockchain.
func (m *MotorConsenso) QuorumMinimo() int {
	return (m.TotalNos() / 2) + 1
}

// ContarTransacoes soma o total de transacoes registradas em uma cadeia de blocos.
func ContarTransacoes(blocos []ledger.Bloco) int {
	total := 0
	for _, b := range blocos {
		total += len(b.Transacoes)
	}
	return total
}

// ValidarCadeiaCompleta verifica hashes, encadeamento, assinaturas de empresas conhecidas
// e reexecuta todas as transacoes para rejeitar qualquer historico adulterado.
func (m *MotorConsenso) ValidarCadeiaCompleta(blocos []ledger.Bloco) error {
	if err := ledger.ValidarCadeia(blocos); err != nil {
		return err
	}

	for i := 1; i < len(blocos); i++ {
		b := blocos[i]
		if pubKey, existe := m.obterChaveParceiro(b.EmpresasID); existe {
			if !ledger.VerificarAssinatura(pubKey, []byte(b.Hash), b.Assinatura_Empresa) {
				return fmt.Errorf("assinatura da empresa %s invalida no bloco %d", b.EmpresasID, b.Index)
			}
		}
	}

	if len(blocos) > 1 {
		cadeiaTemp, err := ledger.NovaCadeia("")
		if err != nil {
			return err
		}
		if err := cadeiaTemp.SubstituirCadeia(blocos); err != nil {
			return err
		}
	}

	return nil
}

// VerificarIntegridadeLocal confere se a cadeia local nao sofreu adulteracao em memoria ou disco.
func (m *MotorConsenso) VerificarIntegridadeLocal() error {
	if m.cadeia == nil {
		return errors.New("cadeia local nao inicializada")
	}
	if err := m.ValidarCadeiaCompleta(m.cadeia.ObterBlocos()); err != nil {
		return fmt.Errorf("%w: %v", ErrCadeiaLocalAdulterada, err)
	}
	return nil
}

// StatusLocal devolve o resumo atual do ledger local para monitoramento, auditoria e consenso.
func (m *MotorConsenso) StatusLocal() StatusLedgerResponse {
	if m.cadeia == nil {
		return StatusLedgerResponse{
			EmpresaID:          m.empresaID,
			ChavePublica:       m.chavesEmpresa.ChavePublica,
			Integra:            false,
			ModoSomenteLeitura: true,
		}
	}

	blocos := m.cadeia.ObterBlocos()
	ultimo := blocos[len(blocos)-1]
	integra := m.ValidarCadeiaCompleta(blocos) == nil

	return StatusLedgerResponse{
		EmpresaID:       m.empresaID,
		ChavePublica:    m.chavesEmpresa.ChavePublica,
		Altura:          ultimo.Index + 1,
		UltimoHash:      ultimo.Hash,
		TotalTransacoes: ContarTransacoes(blocos),
		Integra:         integra,
	}
}

// TemQuorumEscrita verifica quantos servidores saudaveis estao ativos e se atingem o quorum de maioria.
func (m *MotorConsenso) TemQuorumEscrita(ctx context.Context) (int, int, bool) {
	necessario := m.QuorumMinimo()
	ativos := 0
	if m.VerificarIntegridadeLocal() == nil {
		ativos = 1
	}

	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, parceiro := range m.parceiros {
		wg.Add(1)
		go func(p config.Parceiro) {
			defer wg.Done()
			status, err := m.consultarStatusParceiro(ctx, p)
			if err != nil || !status.Integra {
				return
			}
			if status.ChavePublica != "" {
				m.RegistrarChaveParceiro(p.ID, status.ChavePublica)
			}
			mu.Lock()
			ativos++
			mu.Unlock()
		}(parceiro)
	}
	wg.Wait()

	return ativos, necessario, ativos >= necessario
}

// SubmeterTransacoes monta um novo bloco assinado pela empresa e executa o consenso em duas fases.
func (m *MotorConsenso) SubmeterTransacoes(ctx context.Context, transacoes []ledger.Transacao) (ResultadoConsenso, error) {
	if len(transacoes) == 0 {
		return ResultadoConsenso{}, errors.New("nenhuma transacao informada para compor o bloco")
	}

	m.muProposta.Lock()
	defer m.muProposta.Unlock()

	if err := m.VerificarIntegridadeLocal(); err != nil {
		return ResultadoConsenso{}, err
	}

	// Sincroniza primeiro caso este no tenha perdido blocos enquanto esteve fora do ar.
	_, _, _ = m.sincronizarComRede(ctx)

	bloco := ledger.NovoBloco(m.cadeia.UltimoBloco(), transacoes, m.empresaID)
	if strings.TrimSpace(m.chavesEmpresa.ChavePrivada) != "" {
		assinatura, err := ledger.AssinarDados(m.chavesEmpresa.ChavePrivada, []byte(bloco.Hash))
		if err != nil {
			return ResultadoConsenso{}, fmt.Errorf("erro ao assinar bloco pela empresa %s: %w", m.empresaID, err)
		}
		bloco.Assinatura_Empresa = assinatura
	}

	return m.proporEConfirmarBloco(ctx, bloco)
}

func (m *MotorConsenso) proporEConfirmarBloco(ctx context.Context, bloco ledger.Bloco) (ResultadoConsenso, error) {
	quorum := m.QuorumMinimo()

	// Fase 1 (Prepare local): simula a aplicacao do bloco sem gravar ainda na cadeia.
	if err := m.cadeia.ValidarPropostaBloco(bloco); err != nil {
		return ResultadoConsenso{QuorumNecessario: quorum}, fmt.Errorf("bloco invalido na validacao local: %w", err)
	}

	m.muPendentes.Lock()
	m.propostasPendentes[bloco.Hash] = bloco
	m.muPendentes.Unlock()

	type resultadoVoto struct {
		empresaID string
		aprovado  bool
		motivo    string
		falhaRede bool
	}

	chResultados := make(chan resultadoVoto, len(m.parceiros))
	var wg sync.WaitGroup

	for id, parceiro := range m.parceiros {
		wg.Add(1)
		go func(empID string, p config.Parceiro) {
			defer wg.Done()
			voto, err := m.enviarPropostaParceiro(ctx, p, bloco)
			if err != nil {
				chResultados <- resultadoVoto{empresaID: empID, falhaRede: true, motivo: err.Error()}
				return
			}
			chResultados <- resultadoVoto{
				empresaID: empID,
				aprovado:  voto.Aprovado,
				motivo:    voto.Motivo,
			}
		}(id, parceiro)
	}
	wg.Wait()
	close(chResultados)

	votosFavoraveis := 1
	aprovadores := []string{m.empresaID}
	var motivosRejeicao []string

	for res := range chResultados {
		if res.aprovado {
			votosFavoraveis++
			aprovadores = append(aprovadores, res.empresaID)
		} else if !res.falhaRede && res.motivo != "" {
			motivosRejeicao = append(motivosRejeicao, fmt.Sprintf("%s: %s", res.empresaID, res.motivo))
		}
	}
	sort.Strings(aprovadores)

	if votosFavoraveis < quorum {
		m.abortarNosParceiros(ctx, bloco.Hash, aprovadores)
		resultado := ResultadoConsenso{
			VotosFavoraveis:  votosFavoraveis,
			QuorumNecessario: quorum,
			Participantes:    aprovadores,
		}
		if len(motivosRejeicao) > 0 {
			sort.Strings(motivosRejeicao)
			return resultado, fmt.Errorf("proposta de bloco rejeitada pelo consorcio: %s", strings.Join(motivosRejeicao, "; "))
		}
		return resultado, ErrQuorumInsuficiente
	}

	// Fase 2 (Commit): quorum atingido, efetiva localmente e ordena commit nos parceiros.
	if err := m.cadeia.AdicionarBloco(bloco); err != nil {
		m.abortarNosParceiros(ctx, bloco.Hash, aprovadores)
		return ResultadoConsenso{QuorumNecessario: quorum}, fmt.Errorf("erro ao confirmar bloco localmente: %w", err)
	}

	m.muPendentes.Lock()
	delete(m.propostasPendentes, bloco.Hash)
	m.muPendentes.Unlock()

	var wgCommit sync.WaitGroup
	for _, parceiro := range m.parceiros {
		wgCommit.Add(1)
		go func(p config.Parceiro) {
			defer wgCommit.Done()
			_ = m.enviarConfirmacaoParceiro(ctx, p, bloco)
		}(parceiro)
	}
	wgCommit.Wait()

	return ResultadoConsenso{
		BlocoConfirmado:  bloco,
		VotosFavoraveis:  votosFavoraveis,
		QuorumNecessario: quorum,
		Participantes:    aprovadores,
	}, nil
}

// ReceberPropostaBloco valida um bloco candidato enviado por outro no na Fase 1 (Prepare).
func (m *MotorConsenso) ReceberPropostaBloco(bloco ledger.Bloco) error {
	if err := m.VerificarIntegridadeLocal(); err != nil {
		return err
	}
	if strings.TrimSpace(bloco.EmpresasID) == "" {
		return errors.New("empresa propositora obrigatoria no bloco")
	}
	if strings.TrimSpace(bloco.Assinatura_Empresa) == "" {
		return errors.New("assinatura da empresa propositora obrigatoria")
	}
	if pubKey, existe := m.obterChaveParceiro(bloco.EmpresasID); existe {
		if !ledger.VerificarAssinatura(pubKey, []byte(bloco.Hash), bloco.Assinatura_Empresa) {
			return fmt.Errorf("assinatura da empresa %s invalida para o bloco %d", bloco.EmpresasID, bloco.Index)
		}
	}

	if err := m.cadeia.ValidarPropostaBloco(bloco); err != nil {
		return err
	}

	m.muPendentes.Lock()
	m.propostasPendentes[bloco.Hash] = bloco
	m.muPendentes.Unlock()

	return nil
}

// ReceberConfirmacaoBloco efetiva na cadeia local um bloco aprovado na Fase 2 (Commit).
func (m *MotorConsenso) ReceberConfirmacaoBloco(req ConfirmacaoBlocoRequest) error {
	if err := m.VerificarIntegridadeLocal(); err != nil {
		return err
	}

	hash := strings.TrimSpace(req.HashBloco)
	if hash == "" && req.Bloco != nil {
		hash = req.Bloco.Hash
	}
	if hash == "" {
		return errors.New("hash do bloco obrigatorio na confirmacao")
	}

	// Se o bloco ja foi confirmado anteriormente (idempotencia), retorna sucesso sem duplicar.
	ultimo := m.cadeia.UltimoBloco()
	if ultimo.Hash == hash {
		m.muPendentes.Lock()
		delete(m.propostasPendentes, hash)
		m.muPendentes.Unlock()
		return nil
	}

	m.muPendentes.Lock()
	bloco, existe := m.propostasPendentes[hash]
	m.muPendentes.Unlock()

	if !existe {
		if req.Bloco == nil || req.Bloco.Hash != hash {
			return fmt.Errorf("proposta de bloco %s nao encontrada para confirmacao", hash)
		}
		bloco = *req.Bloco
	}

	if pubKey, conhece := m.obterChaveParceiro(bloco.EmpresasID); conhece {
		if !ledger.VerificarAssinatura(pubKey, []byte(bloco.Hash), bloco.Assinatura_Empresa) {
			return fmt.Errorf("assinatura da empresa %s invalida na confirmacao do bloco %d", bloco.EmpresasID, bloco.Index)
		}
	}

	if err := m.cadeia.AdicionarBloco(bloco); err != nil {
		return err
	}

	m.muPendentes.Lock()
	delete(m.propostasPendentes, hash)
	m.muPendentes.Unlock()

	return nil
}

// ReceberAbortBloco descarta uma proposta pendente quando o consenso nao atingiu quorum.
func (m *MotorConsenso) ReceberAbortBloco(hashBloco string) {
	m.muPendentes.Lock()
	delete(m.propostasPendentes, strings.TrimSpace(hashBloco))
	m.muPendentes.Unlock()
}

// SincronizarComRede consulta os parceiros, descarta cadeias adulteradas e adota
// a cadeia integra com maior quantidade de blocos e transacoes.
func (m *MotorConsenso) SincronizarComRede(ctx context.Context) (bool, string, error) {
	m.muProposta.Lock()
	defer m.muProposta.Unlock()
	return m.sincronizarComRede(ctx)
}

func (m *MotorConsenso) sincronizarComRede(ctx context.Context) (bool, string, error) {
	type respostaCadeia struct {
		empresaID string
		blocos    []ledger.Bloco
	}

	chCadeias := make(chan respostaCadeia, len(m.parceiros))
	var wg sync.WaitGroup

	for id, parceiro := range m.parceiros {
		wg.Add(1)
		go func(empID string, p config.Parceiro) {
			defer wg.Done()
			blocos, err := m.buscarBlocosParceiro(ctx, p)
			if err != nil {
				return
			}
			chCadeias <- respostaCadeia{empresaID: empID, blocos: blocos}
		}(id, parceiro)
	}
	wg.Wait()
	close(chCadeias)

	locais := m.cadeia.ObterBlocos()
	localIntegra := m.ValidarCadeiaCompleta(locais) == nil

	var melhorOrigem string
	var melhorCadeia []ledger.Bloco
	melhorBlocos := len(locais)
	melhorTxs := ContarTransacoes(locais)

	if !localIntegra {
		melhorBlocos = 0
		melhorTxs = -1
	}

	for item := range chCadeias {
		// Rejeita automaticamente qualquer cadeia remota que tenha historico adulterado.
		if err := m.ValidarCadeiaCompleta(item.blocos); err != nil {
			continue
		}

		qtdBlocos := len(item.blocos)
		qtdTxs := ContarTransacoes(item.blocos)

		ehMelhor := qtdBlocos > melhorBlocos || (qtdBlocos == melhorBlocos && qtdTxs > melhorTxs)
		if ehMelhor {
			melhorOrigem = item.empresaID
			melhorCadeia = item.blocos
			melhorBlocos = qtdBlocos
			melhorTxs = qtdTxs
		}
	}

	if melhorCadeia == nil {
		if !localIntegra {
			return false, "", ErrCadeiaLocalAdulterada
		}
		return false, "", nil
	}

	if err := m.cadeia.SubstituirCadeia(melhorCadeia); err != nil {
		return false, "", err
	}

	return true, melhorOrigem, nil
}

func (m *MotorConsenso) abortarNosParceiros(ctx context.Context, hashBloco string, alvos []string) {
	m.muPendentes.Lock()
	delete(m.propostasPendentes, hashBloco)
	m.muPendentes.Unlock()

	var wg sync.WaitGroup
	for _, empID := range alvos {
		if empID == m.empresaID {
			continue
		}
		parceiro, existe := m.parceiros[empID]
		if !existe {
			continue
		}
		wg.Add(1)
		go func(p config.Parceiro) {
			defer wg.Done()
			_ = m.enviarAbortParceiro(ctx, p, hashBloco)
		}(parceiro)
	}
	wg.Wait()
}

func (m *MotorConsenso) consultarStatusParceiro(ctx context.Context, p config.Parceiro) (StatusLedgerResponse, error) {
	urlDestino := fmt.Sprintf("%s/api/v1/ledger/status", p.URLBase)
	ctxTimeout, cancelar := context.WithTimeout(ctx, TimeoutConsenso)
	defer cancelar()

	req, err := http.NewRequestWithContext(ctxTimeout, http.MethodGet, urlDestino, nil)
	if err != nil {
		return StatusLedgerResponse{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := m.clienteHTTP.Do(req)
	if err != nil {
		return StatusLedgerResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return StatusLedgerResponse{}, fmt.Errorf("status inesperado %d", resp.StatusCode)
	}

	var status StatusLedgerResponse
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return StatusLedgerResponse{}, err
	}
	return status, nil
}

func (m *MotorConsenso) enviarPropostaParceiro(ctx context.Context, p config.Parceiro, bloco ledger.Bloco) (VotoBlocoResponse, error) {
	corpo, err := json.Marshal(PropostaBlocoRequest{Bloco: bloco})
	if err != nil {
		return VotoBlocoResponse{}, err
	}

	urlDestino := fmt.Sprintf("%s/api/v1/ledger/propor", p.URLBase)
	ctxTimeout, cancelar := context.WithTimeout(ctx, TimeoutConsenso)
	defer cancelar()

	req, err := http.NewRequestWithContext(ctxTimeout, http.MethodPost, urlDestino, bytes.NewReader(corpo))
	if err != nil {
		return VotoBlocoResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.clienteHTTP.Do(req)
	if err != nil {
		return VotoBlocoResponse{}, err
	}
	defer resp.Body.Close()

	var voto VotoBlocoResponse
	if err := json.NewDecoder(resp.Body).Decode(&voto); err != nil {
		return VotoBlocoResponse{}, fmt.Errorf("resposta invalida de %s (status %d)", p.ID, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		voto.Aprovado = false
	}
	return voto, nil
}

func (m *MotorConsenso) enviarConfirmacaoParceiro(ctx context.Context, p config.Parceiro, bloco ledger.Bloco) error {
	payload := ConfirmacaoBlocoRequest{
		HashBloco: bloco.Hash,
		Bloco:     &bloco,
	}
	corpo, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	urlDestino := fmt.Sprintf("%s/api/v1/ledger/confirmar", p.URLBase)
	ctxTimeout, cancelar := context.WithTimeout(ctx, TimeoutConsenso)
	defer cancelar()

	req, err := http.NewRequestWithContext(ctxTimeout, http.MethodPost, urlDestino, bytes.NewReader(corpo))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.clienteHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("confirmacao rejeitada por %s (status %d)", p.ID, resp.StatusCode)
	}
	return nil
}

func (m *MotorConsenso) enviarAbortParceiro(ctx context.Context, p config.Parceiro, hashBloco string) error {
	corpo, err := json.Marshal(ConfirmacaoBlocoRequest{HashBloco: hashBloco})
	if err != nil {
		return err
	}

	urlDestino := fmt.Sprintf("%s/api/v1/ledger/abortar", p.URLBase)
	ctxTimeout, cancelar := context.WithTimeout(ctx, TimeoutConsenso)
	defer cancelar()

	req, err := http.NewRequestWithContext(ctxTimeout, http.MethodPost, urlDestino, bytes.NewReader(corpo))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.clienteHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

func (m *MotorConsenso) buscarBlocosParceiro(ctx context.Context, p config.Parceiro) ([]ledger.Bloco, error) {
	urlDestino := fmt.Sprintf("%s/api/v1/ledger/blocos", p.URLBase)
	ctxTimeout, cancelar := context.WithTimeout(ctx, TimeoutConsenso)
	defer cancelar()

	req, err := http.NewRequestWithContext(ctxTimeout, http.MethodGet, urlDestino, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := m.clienteHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("parceiro %s retornou status %d", p.ID, resp.StatusCode)
	}

	var blocos []ledger.Bloco
	if err := json.NewDecoder(resp.Body).Decode(&blocos); err != nil {
		return nil, err
	}
	return blocos, nil
}
