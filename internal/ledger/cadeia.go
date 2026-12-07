package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	// PrazoCancelamentoGratuitoSegundos define 2 horas antes da viagem para cancelar sem taxa.
	PrazoCancelamentoGratuitoSegundos int64 = 2 * 3600
	// PercentualRetencaoTardio retem 20% em cancelamentos tardios para compensar os motoristas.
	PercentualRetencaoTardio int64 = 20
)

// StatusEscrow indica o ciclo de vida de uma reserva com pagamento em custodia.
type StatusEscrow string

const (
	EscrowTravado   StatusEscrow = "TRAVADO"
	EscrowLiberado  StatusEscrow = "LIBERADO"
	EscrowCancelado StatusEscrow = "CANCELADO"
)

// EstadoEscrow representa os fundos bloqueados para uma viagem especifica.
type EstadoEscrow struct {
	ReservaID        string         `json:"reserva_id"`
	PassageiroPubKey string         `json:"passageiro_pub_key"`
	ValorTotal       int64          `json:"valor_total"`
	Trechos          []TrechoEscrow `json:"trechos"`
	InicioViagem     int64          `json:"inicio_viagem"`
	Status           StatusEscrow   `json:"status"`
}

// Estado mantem a visao atualizada do ledger derivada da sequencia de blocos.
type Estado struct {
	Saldos         map[string]int64         `json:"saldos"`
	Nonces         map[string]uint64        `json:"nonces"`
	TXsProcessadas map[string]bool          `json:"txs_processadas"`
	Escrows        map[string]*EstadoEscrow `json:"escrows"`
}

// Cadeia gerencia os blocos encadeados, o estado atual e a persistencia em disco.
type Cadeia struct {
	mu             sync.RWMutex
	Blocos         []Bloco
	Estado         Estado
	CaminhoArquivo string
}

// novoEstadoVazio inicializa os mapas do estado para evitar escritas em mapas nulos.
func novoEstadoVazio() Estado {
	return Estado{
		Saldos:         make(map[string]int64),
		Nonces:         make(map[string]uint64),
		TXsProcessadas: make(map[string]bool),
		Escrows:        make(map[string]*EstadoEscrow),
	}
}

// ehMotoristaDoEscrow informa se a chave publica pertence a um dos motoristas dos trechos da reserva.
func ehMotoristaDoEscrow(esc *EstadoEscrow, pubKey string) bool {
	for _, t := range esc.Trechos {
		if t.MotoristaPubKey == pubKey {
			return true
		}
	}
	return false
}

// aplicarTransacao valida autenticidade, nonce, duplicidade e regras de negocio antes de alterar o estado.
func aplicarTransacao(estado *Estado, tx Transacao) error {
	if tx.ID == "" {
		return fmt.Errorf("transacao sem ID")
	}
	if estado.TXsProcessadas[tx.ID] {
		return fmt.Errorf("transacao %s ja processada", tx.ID)
	}
	if !VerificarTransacao(tx) {
		return fmt.Errorf("assinatura inválida na transação %s", tx.ID)
	}
	if tx.Nonce <= estado.Nonces[tx.Origem] {
		return fmt.Errorf("nonce invalido para %s: recebido %d, esperado > %d", tx.Origem, tx.Nonce, estado.Nonces[tx.Origem])
	}

	switch tx.Tipo {
	case TipoCredito:
		var p PayloadCredito
		if err := json.Unmarshal(tx.Payload, &p); err != nil {
			return fmt.Errorf("payload credito invalido: %w", err)
		}
		if p.Destino == "" || p.Valor <= 0 {
			return fmt.Errorf("destino vazio ou valor <= 0 no credito")
		}
		estado.Saldos[p.Destino] += p.Valor

	case TipoSaque:
		var p PayloadSaque
		if err := json.Unmarshal(tx.Payload, &p); err != nil {
			return fmt.Errorf("payload saque invalido: %w", err)
		}
		if p.Valor <= 0 {
			return fmt.Errorf("valor <= 0 no saque")
		}
		if p.Origem != "" && p.Origem != tx.Origem {
			return fmt.Errorf("apenas o titular pode sacar da propria carteira")
		}
		if estado.Saldos[tx.Origem] < p.Valor {
			return fmt.Errorf("saldo insuficiente para saque: tem R$ %d, precisa de R$ %d", estado.Saldos[tx.Origem], p.Valor)
		}
		estado.Saldos[tx.Origem] -= p.Valor

	case TipoEscrowLock:
		var p PayloadEscrowLock
		if err := json.Unmarshal(tx.Payload, &p); err != nil {
			return fmt.Errorf("payload escrow_lock invalido: %w", err)
		}
		if p.ReservaID == "" || p.ValorTotal <= 0 || len(p.Trechos) == 0 {
			return fmt.Errorf("dados obrigatorios ausentes no escrow_lock")
		}
		if _, existe := estado.Escrows[p.ReservaID]; existe {
			return fmt.Errorf("escrow para reserva %s ja existe", p.ReservaID)
		}

		var somaTrechos int64
		for _, t := range p.Trechos {
			if t.MotoristaPubKey == "" || t.Valor <= 0 {
				return fmt.Errorf("trecho invalido no escrow_lock")
			}
			somaTrechos += t.Valor
		}
		if somaTrechos != p.ValorTotal {
			return fmt.Errorf("soma dos trechos (%d) difere do valor total (%d)", somaTrechos, p.ValorTotal)
		}
		if estado.Saldos[tx.Origem] < p.ValorTotal {
			return fmt.Errorf("saldo insuficiente: tem %d, precisa de %d", estado.Saldos[tx.Origem], p.ValorTotal)
		}

		estado.Saldos[tx.Origem] -= p.ValorTotal
		estado.Escrows[p.ReservaID] = &EstadoEscrow{
			ReservaID:        p.ReservaID,
			PassageiroPubKey: tx.Origem,
			ValorTotal:       p.ValorTotal,
			Trechos:          p.Trechos,
			InicioViagem:     p.InicioViagem,
			Status:           EscrowTravado,
		}

	case TipoEscrowRelease:
		var p PayloadEscrowRelease
		if err := json.Unmarshal(tx.Payload, &p); err != nil {
			return fmt.Errorf("payload escrow_release invalido: %w", err)
		}
		esc, existe := estado.Escrows[p.ReservaID]
		if !existe {
			return fmt.Errorf("escrow %s nao encontrado", p.ReservaID)
		}
		if esc.Status != EscrowTravado {
			return fmt.Errorf("escrow %s nao esta travado (status: %s)", p.ReservaID, esc.Status)
		}
		if tx.Origem != esc.PassageiroPubKey {
			return fmt.Errorf("apenas o passageiro pode liberar o escrow %s", p.ReservaID)
		}

		for _, t := range esc.Trechos {
			estado.Saldos[t.MotoristaPubKey] += t.Valor
		}
		esc.Status = EscrowLiberado

	case TipoCancelamento:
		var p PayloadCancelamento
		if err := json.Unmarshal(tx.Payload, &p); err != nil {
			return fmt.Errorf("payload cancelamento invalido: %w", err)
		}
		esc, existe := estado.Escrows[p.ReservaID]
		if !existe {
			return fmt.Errorf("escrow %s nao encontrado", p.ReservaID)
		}
		if esc.Status != EscrowTravado {
			return fmt.Errorf("escrow %s nao esta travado (status: %s)", p.ReservaID, esc.Status)
		}

		ehPassageiro := tx.Origem == esc.PassageiroPubKey
		ehMotorista := ehMotoristaDoEscrow(esc, tx.Origem)
		if !ehPassageiro && !ehMotorista {
			return fmt.Errorf("apenas o passageiro ou motorista participante pode cancelar o escrow %s", p.ReservaID)
		}

		tempoRestante := esc.InicioViagem - tx.Timestamp
		// Se o cancelamento partir do motorista, o passageiro sempre recebe 100% de reembolso.
		if ehMotorista || tempoRestante >= PrazoCancelamentoGratuitoSegundos {
			estado.Saldos[esc.PassageiroPubKey] += esc.ValorTotal
		} else {
			retencaoTotal := (esc.ValorTotal * PercentualRetencaoTardio) / 100
			reembolso := esc.ValorTotal - retencaoTotal
			estado.Saldos[esc.PassageiroPubKey] += reembolso

			var distribuido int64
			for _, t := range esc.Trechos {
				parte := (t.Valor * PercentualRetencaoTardio) / 100
				estado.Saldos[t.MotoristaPubKey] += parte
				distribuido += parte
			}
			// Garante conservacao exata de tokens caso haja resto de divisao inteira.
			if resto := retencaoTotal - distribuido; resto > 0 {
				estado.Saldos[esc.Trechos[0].MotoristaPubKey] += resto
			}
		}
		esc.Status = EscrowCancelado

	case TipoAvaliacao:
		var p PayloadAvaliacao
		if err := json.Unmarshal(tx.Payload, &p); err != nil {
			return fmt.Errorf("payload avaliacao invalido: %w", err)
		}
		if p.Alvo == "" || p.ReservaID == "" {
			return fmt.Errorf("alvo e reserva_id obrigatorios na avaliacao")
		}
		if tx.Origem == p.Alvo {
			return fmt.Errorf("usuario nao pode avaliar a si mesmo")
		}
		if p.Categoria != "AVALIACAO" && p.Categoria != "NO_SHOW" && p.Categoria != "DENUNCIA" {
			return fmt.Errorf("categoria de avaliacao invalida: %s", p.Categoria)
		}
		if p.Categoria == "AVALIACAO" && (p.Nota < 1 || p.Nota > 5) {
			return fmt.Errorf("nota de avaliacao deve ser entre 1 e 5")
		}

		esc, existe := estado.Escrows[p.ReservaID]
		if !existe {
			return fmt.Errorf("reserva %s inexistente para avaliacao", p.ReservaID)
		}
		if p.Categoria == "AVALIACAO" && esc.Status != EscrowLiberado {
			return fmt.Errorf("avaliacao de nota exige viagem concluida na reserva %s", p.ReservaID)
		}

		passageiroAvaliaMotorista := tx.Origem == esc.PassageiroPubKey && ehMotoristaDoEscrow(esc, p.Alvo)
		motoristaAvaliaPassageiro := ehMotoristaDoEscrow(esc, tx.Origem) && p.Alvo == esc.PassageiroPubKey
		if !passageiroAvaliaMotorista && !motoristaAvaliaPassageiro {
			return fmt.Errorf("origem e alvo nao participaram juntos da reserva %s", p.ReservaID)
		}

	default:
		return fmt.Errorf("tipo de transacao desconhecido: %s", tx.Tipo)
	}

	estado.Nonces[tx.Origem] = tx.Nonce
	estado.TXsProcessadas[tx.ID] = true
	return nil
}

// clonarEstado cria uma copia independente do Estado para validar blocos antes de efetiva-los.
func clonarEstado(orig Estado) Estado {
	copia := novoEstadoVazio()
	for k, v := range orig.Saldos {
		copia.Saldos[k] = v
	}
	for k, v := range orig.Nonces {
		copia.Nonces[k] = v
	}
	for k, v := range orig.TXsProcessadas {
		copia.TXsProcessadas[k] = v
	}
	for k, esc := range orig.Escrows {
		escCopia := *esc
		trechosCopia := make([]TrechoEscrow, len(esc.Trechos))
		copy(trechosCopia, esc.Trechos)
		escCopia.Trechos = trechosCopia
		copia.Escrows[k] = &escCopia
	}
	return copia
}

// reconstruirEstado valida a integridade da cadeia de blocos e recalcula o Estado do zero.
func reconstruirEstado(blocos []Bloco) (Estado, error) {
	if err := ValidarCadeia(blocos); err != nil {
		return Estado{}, err
	}
	estado := novoEstadoVazio()
	for _, bloco := range blocos {
		for _, tx := range bloco.Transacoes {
			if err := aplicarTransacao(&estado, tx); err != nil {
				return Estado{}, fmt.Errorf("erro no bloco %d (tx %s): %w", bloco.Index, tx.ID, err)
			}
		}
	}
	return estado, nil
}

// salvarEmDisco persiste os blocos da cadeia em formato JSON quando CaminhoArquivo esta definido.
func (c *Cadeia) salvarEmDisco() error {
	if c.CaminhoArquivo == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.CaminhoArquivo), 0755); err != nil {
		return fmt.Errorf("erro ao criar diretorio da cadeia: %w", err)
	}
	dados, err := json.MarshalIndent(c.Blocos, "", "  ")
	if err != nil {
		return fmt.Errorf("erro ao serializar cadeia: %w", err)
	}
	if err := os.WriteFile(c.CaminhoArquivo, dados, 0644); err != nil {
		return fmt.Errorf("erro ao gravar arquivo da cadeia: %w", err)
	}
	return nil
}

// NovaCadeia carrega uma cadeia existente do disco ou inicializa uma nova com o bloco inicial.
func NovaCadeia(caminhoArquivo string) (*Cadeia, error) {
	c := &Cadeia{
		CaminhoArquivo: caminhoArquivo,
	}

	if caminhoArquivo != "" {
		dados, err := os.ReadFile(caminhoArquivo)
		if err == nil {
			var blocos []Bloco
			if err := json.Unmarshal(dados, &blocos); err != nil {
				return nil, fmt.Errorf("erro ao ler JSON da cadeia: %w", err)
			}
			estado, err := reconstruirEstado(blocos)
			if err != nil {
				return nil, fmt.Errorf("cadeia salva invalida: %w", err)
			}
			c.Blocos = blocos
			c.Estado = estado
			return c, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("erro ao abrir arquivo da cadeia: %w", err)
		}
	}

	c.Blocos = []Bloco{NovoBlocoInicial()}
	c.Estado = novoEstadoVazio()
	if err := c.salvarEmDisco(); err != nil {
		return nil, err
	}
	return c, nil
}

// validarBlocoSemTrava verifica o encadeamento e simula as transacoes do bloco sem alterar a cadeia.
func (c *Cadeia) validarBlocoSemTrava(bloco Bloco) (Estado, error) {
	ultimo := c.Blocos[len(c.Blocos)-1]
	if bloco.Index != ultimo.Index+1 {
		return Estado{}, fmt.Errorf("indice invalido: recebido %d, esperado %d", bloco.Index, ultimo.Index+1)
	}
	if bloco.HashAnt != ultimo.Hash {
		return Estado{}, fmt.Errorf("hash_ant invalido no bloco %d", bloco.Index)
	}
	if err := bloco.ValidarEstrutura(); err != nil {
		return Estado{}, err
	}

	novoEstado := clonarEstado(c.Estado)
	for _, tx := range bloco.Transacoes {
		if err := aplicarTransacao(&novoEstado, tx); err != nil {
			return Estado{}, fmt.Errorf("transacao %s rejeitada no bloco %d: %w", tx.ID, bloco.Index, err)
		}
	}
	return novoEstado, nil
}

// ValidarTransacao simula a execucao de uma transacao contra o estado atual sem grava-la na cadeia.
func (c *Cadeia) ValidarTransacao(tx Transacao) error {
	c.mu.RLock()
	defer c.mu.RUnlock()

	copia := clonarEstado(c.Estado)
	return aplicarTransacao(&copia, tx)
}

// ValidarPropostaBloco verifica se um bloco candidato e valido sobre o topo atual sem efetiva-lo.
func (c *Cadeia) ValidarPropostaBloco(bloco Bloco) error {
	c.mu.RLock()
	defer c.mu.RUnlock()

	_, err := c.validarBlocoSemTrava(bloco)
	return err
}

// AdicionarBloco valida o encadeamento e aplica todas as transacoes do bloco de forma atomica.
func (c *Cadeia) AdicionarBloco(bloco Bloco) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	novoEstado, err := c.validarBlocoSemTrava(bloco)
	if err != nil {
		return err
	}

	copiaBloco := bloco
	copiaTxs := make([]Transacao, len(bloco.Transacoes))
	copy(copiaTxs, bloco.Transacoes)
	copiaBloco.Transacoes = copiaTxs

	c.Blocos = append(c.Blocos, copiaBloco)
	c.Estado = novoEstado
	return c.salvarEmDisco()
}

// SubstituirCadeia adota uma cadeia mais longa recebida de outro no do consorcio apos validacao completa.
func (c *Cadeia) SubstituirCadeia(novosBlocos []Bloco) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(novosBlocos) <= len(c.Blocos) {
		return fmt.Errorf("cadeia recebida (%d blocos) nao é maior que a atual (%d blocos)",
			len(novosBlocos), len(c.Blocos))
	}

	novoEstado, err := reconstruirEstado(novosBlocos)
	if err != nil {
		return fmt.Errorf("cadeia recebida invalida: %w", err)
	}

	copiaBlocos := make([]Bloco, len(novosBlocos))
	copy(copiaBlocos, novosBlocos)

	c.Blocos = copiaBlocos
	c.Estado = novoEstado
	return c.salvarEmDisco()
}

// ObterSaldo retorna o saldo disponivel de uma chave publica.
func (c *Cadeia) ObterSaldo(pubKey string) int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Estado.Saldos[pubKey]
}

// ObterNonce retorna o ultimo nonce confirmado para uma chave publica.
func (c *Cadeia) ObterNonce(pubKey string) uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Estado.Nonces[pubKey]
}

// ObterEscrow retorna uma copia do estado atual de uma reserva em custodia.
func (c *Cadeia) ObterEscrow(reservaID string) (EstadoEscrow, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	esc, existe := c.Estado.Escrows[reservaID]
	if !existe {
		return EstadoEscrow{}, false
	}
	copia := *esc
	trechos := make([]TrechoEscrow, len(esc.Trechos))
	copy(trechos, esc.Trechos)
	copia.Trechos = trechos
	return copia, true
}

// ObterBlocos retorna uma copia profunda da lista de blocos da cadeia.
func (c *Cadeia) ObterBlocos() []Bloco {
	c.mu.RLock()
	defer c.mu.RUnlock()

	copia := make([]Bloco, len(c.Blocos))
	for i, b := range c.Blocos {
		bCopia := b
		txs := make([]Transacao, len(b.Transacoes))
		copy(txs, b.Transacoes)
		bCopia.Transacoes = txs
		copia[i] = bCopia
	}
	return copia
}

// UltimoBloco retorna uma copia do bloco mais recente confirmado na cadeia.
func (c *Cadeia) UltimoBloco() Bloco {
	c.mu.RLock()
	defer c.mu.RUnlock()

	ultimo := c.Blocos[len(c.Blocos)-1]
	txs := make([]Transacao, len(ultimo.Transacoes))
	copy(txs, ultimo.Transacoes)
	ultimo.Transacoes = txs
	return ultimo
}
