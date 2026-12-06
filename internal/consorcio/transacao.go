package consorcio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"vaijunto/internal/config"
	"vaijunto/internal/domain"
	"vaijunto/internal/ledger"
	"vaijunto/internal/store"
)

const (
	TimeoutFase2PC = 3 * time.Second
)

// InfoPagamentoEscrow traz os dados necessarios para travar tokens do passageiro
// na blockchain logo apos a Fase 1 (Prepare) e antes da Fase 2 (Commit) do 2PC.
type InfoPagamentoEscrow struct {
	ChavesPassageiro ledger.ParChaves
	Nonce            uint64
	ValorTotal       int64
	Trechos          []ledger.TrechoEscrow
	InicioViagem     int64
}

// CoordenadorTransacao orquestra o protocolo Two-Phase Commit (2PC) para reservas multiempresa.
type CoordenadorTransacao struct {
	minhaEmpresaID string
	catalogo       *store.CatalogoCaronas
	clienteHTTP    *http.Client
	parceiros      map[string]config.Parceiro
	consenso       *MotorConsenso
}

// NovoCoordenadorTransacao cria uma nova instância do coordenador 2PC.
func NovoCoordenadorTransacao(
	minhaEmpresaID string,
	catalogo *store.CatalogoCaronas,
	parceiros map[string]config.Parceiro,
	clienteHTTP *http.Client,
) *CoordenadorTransacao {
	if clienteHTTP == nil {
		clienteHTTP = &http.Client{
			Timeout: TimeoutFase2PC,
		}
	}

	return &CoordenadorTransacao{
		minhaEmpresaID: minhaEmpresaID,
		catalogo:       catalogo,
		clienteHTTP:    clienteHTTP,
		parceiros:      parceiros,
	}
}

// ConfigurarConsenso conecta o coordenador 2PC ao motor de consenso da blockchain.
func (c *CoordenadorTransacao) ConfigurarConsenso(consenso *MotorConsenso) {
	c.consenso = consenso
}

// ReservarItinerario executa o Two-Phase Commit completo para confirmar todos os trechos ou nenhum.
func (c *CoordenadorTransacao) ReservarItinerario(
	ctx context.Context,
	idReserva string,
	passageiroID string,
	quantidadeAssentos int,
	trechos []domain.ReferenciaTrecho,
) (*domain.Reserva, error) {
	return c.ReservarItinerarioComEscrow(ctx, idReserva, passageiroID, quantidadeAssentos, trechos, nil)
}

// ReservarItinerarioComEscrow executa o 2PC dos assentos e, entre o Prepare e o Commit,
// submete a transacao ESCROW_LOCK para o consenso da blockchain.
func (c *CoordenadorTransacao) ReservarItinerarioComEscrow(
	ctx context.Context,
	idReserva string,
	passageiroID string,
	quantidadeAssentos int,
	trechos []domain.ReferenciaTrecho,
	infoEscrow *InfoPagamentoEscrow,
) (*domain.Reserva, error) {
	if len(trechos) == 0 {
		return nil, errors.New("itinerário não possui trechos")
	}

	// 1. Agrupa os trechos por empresa proprietária
	trechosPorEmpresa := make(map[string][]domain.ReferenciaTrecho)
	for _, ref := range trechos {
		trechosPorEmpresa[ref.EmpresaID] = append(trechosPorEmpresa[ref.EmpresaID], ref)
	}

	// Ordena as empresas em ordem alfabética para evitar deadlock
	empresasOrdenadas := make([]string, 0, len(trechosPorEmpresa))
	for empID := range trechosPorEmpresa {
		empresasOrdenadas = append(empresasOrdenadas, empID)
	}
	sort.Strings(empresasOrdenadas)

	// Fase 1: Prepare
	empresasPreparadasComSucesso := make([]string, 0, len(empresasOrdenadas))
	var falhaPrepare error

	for _, empID := range empresasOrdenadas {
		trechosDaEmpresa := trechosPorEmpresa[empID]

		var err error
		if empID == c.minhaEmpresaID {
			// Trechos locais: prepara diretamente no catálogo da própria empresa
			_, err = c.catalogo.PrepararReserva(
				idReserva,
				passageiroID,
				quantidadeAssentos,
				trechosDaEmpresa,
				store.TempoExpiracaoPreparacaoPadrao,
			)
		} else {
			// Trechos remotos: envia POST /api/v1/transacoes/preparar via HTTP REST
			err = c.enviarPrepareRemoto(ctx, empID, idReserva, passageiroID, quantidadeAssentos, trechosDaEmpresa)
		}

		if err != nil {
			falhaPrepare = fmt.Errorf("rejeição na empresa %s: %w", empID, err)
			break
		}

		empresasPreparadasComSucesso = append(empresasPreparadasComSucesso, empID)
	}

	// Fase 2 (parte A): Em caso de falha no Prepare, aborta em todos os participantes
	if falhaPrepare != nil {
		c.abortarEmTodas(ctx, idReserva, empresasPreparadasComSucesso)
		return nil, fmt.Errorf("reserva distribuída abortada: %w", falhaPrepare)
	}

	// Etapa intermediaria (depois do Prepare e antes do Commit): trava os tokens no ledger em consenso
	if c.consenso != nil && infoEscrow != nil {
		if err := c.submeterEscrowLock(ctx, idReserva, infoEscrow); err != nil {
			c.abortarEmTodas(ctx, idReserva, empresasPreparadasComSucesso)
			return nil, fmt.Errorf("reserva abortada pela blockchain: %w", err)
		}
	}

	// Fase 2 (parte B): Todos os participantes e o ledger aprovaram: efetiva o commit nos nós
	for _, empID := range empresasOrdenadas {
		if empID == c.minhaEmpresaID {
			_, _ = c.catalogo.ConfirmarTransacao(idReserva)
		} else {
			_ = c.enviarCommitRemoto(ctx, empID, idReserva)
		}
	}

	// Cria a representação completa da reserva confirmada (com todos os trechos do itinerário) para o coordenador
	ultimaReserva, _ := domain.NovaReserva(idReserva, passageiroID, quantidadeAssentos, trechos)

	// Garante que o coordenador armazena a reserva completa para que o passageiro local possa consultá-la
	c.catalogo.SalvarReservaRegistrada(ultimaReserva)

	return ultimaReserva, nil
}

func (c *CoordenadorTransacao) submeterEscrowLock(ctx context.Context, idReserva string, info *InfoPagamentoEscrow) error {
	payload := ledger.PayloadEscrowLock{
		ReservaID:    idReserva,
		ValorTotal:   info.ValorTotal,
		Trechos:      info.Trechos,
		InicioViagem: info.InicioViagem,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	tx := ledger.Transacao{
		ID:        "escrow-lock-" + idReserva,
		Tipo:      ledger.TipoEscrowLock,
		Origem:    info.ChavesPassageiro.ChavePublica,
		Nonce:     info.Nonce,
		Timestamp: time.Now().Unix(),
		Payload:   payloadBytes,
	}
	if err := ledger.AssinarTransacao(&tx, info.ChavesPassageiro.ChavePrivada); err != nil {
		return err
	}

	_, err = c.consenso.SubmeterTransacoes(ctx, []ledger.Transacao{tx})
	return err
}

func (c *CoordenadorTransacao) abortarEmTodas(ctx context.Context, idReserva string, empresas []string) {
	for _, empID := range empresas {
		if empID == c.minhaEmpresaID {
			_ = c.catalogo.CancelarTransacao(idReserva)
		} else {
			_ = c.enviarAbortRemoto(ctx, empID, idReserva)
		}
	}
}

func (c *CoordenadorTransacao) enviarPrepareRemoto(
	ctx context.Context,
	empresaID string,
	transacaoID string,
	passageiroID string,
	quantidade int,
	trechos []domain.ReferenciaTrecho,
) error {
	parceiro, existe := c.parceiros[empresaID]
	if !existe {
		return fmt.Errorf("parceiro %s não configurado", empresaID)
	}

	trechosDTO := make([]ReferenciaTrechoDTO, 0, len(trechos))
	for _, t := range trechos {
		trechosDTO = append(trechosDTO, ReferenciaTrechoDTO{
			EmpresaID: t.EmpresaID,
			CaronaID:  t.CaronaID,
			Ordem:     t.Ordem,
		})
	}

	reqPayload := PrepararReservaRequest{
		TransacaoID:        transacaoID,
		PassageiroID:       passageiroID,
		QuantidadeAssentos: quantidade,
		Trechos:            trechosDTO,
		TTLMilissegundos:   store.TempoExpiracaoPreparacaoPadrao.Milliseconds(),
	}

	corpoJSON, _ := json.Marshal(reqPayload)
	urlDestino := fmt.Sprintf("%s/api/v1/transacoes/preparar", parceiro.URLBase)

	ctxTimeout, cancel := context.WithTimeout(ctx, TimeoutFase2PC)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctxTimeout, http.MethodPost, urlDestino, bytes.NewReader(corpoJSON))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.clienteHTTP.Do(httpReq)
	if err != nil {
		return fmt.Errorf("timeout/erro de rede: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var respErr RespostaTransacao
		_ = json.NewDecoder(resp.Body).Decode(&respErr)
		return fmt.Errorf("recusa remota (status %d): %s", resp.StatusCode, respErr.Mensagem)
	}

	return nil
}

func (c *CoordenadorTransacao) enviarCommitRemoto(ctx context.Context, empresaID string, transacaoID string) error {
	parceiro, existe := c.parceiros[empresaID]
	if !existe {
		return fmt.Errorf("parceiro %s não configurado", empresaID)
	}

	urlDestino := fmt.Sprintf("%s/api/v1/transacoes/%s/confirmar", parceiro.URLBase, transacaoID)
	ctxTimeout, cancel := context.WithTimeout(ctx, TimeoutFase2PC)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctxTimeout, http.MethodPost, urlDestino, nil)
	if err != nil {
		return err
	}

	resp, err := c.clienteHTTP.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return nil
}

func (c *CoordenadorTransacao) enviarAbortRemoto(ctx context.Context, empresaID string, transacaoID string) error {
	parceiro, existe := c.parceiros[empresaID]
	if !existe {
		return fmt.Errorf("parceiro %s não configurado", empresaID)
	}

	urlDestino := fmt.Sprintf("%s/api/v1/transacoes/%s/cancelar", parceiro.URLBase, transacaoID)
	ctxTimeout, cancel := context.WithTimeout(ctx, TimeoutFase2PC)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctxTimeout, http.MethodPost, urlDestino, nil)
	if err != nil {
		return err
	}

	resp, err := c.clienteHTTP.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return nil
}

// PropagarCancelamento notifica as empresas participantes para cancelarem uma reserva confirmada e liberarem assentos
func (c *CoordenadorTransacao) PropagarCancelamento(ctx context.Context, idReserva string, trechos []domain.ReferenciaTrecho) {
	empresasNotificadas := make(map[string]bool)
	for _, ref := range trechos {
		if ref.EmpresaID != "" && ref.EmpresaID != c.minhaEmpresaID && !empresasNotificadas[ref.EmpresaID] {
			empresasNotificadas[ref.EmpresaID] = true
			_ = c.enviarAbortRemoto(ctx, ref.EmpresaID, idReserva)
		}
	}
	// Notifica tambem todas as parceiras configuradas para garantir que qualquer no com a reserva sincronize
	for empID := range c.parceiros {
		if !empresasNotificadas[empID] {
			empresasNotificadas[empID] = true
			_ = c.enviarAbortRemoto(ctx, empID, idReserva)
		}
	}
}
