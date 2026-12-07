package ledger

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// TipoTransacao identifica a operacao registrada no livro-razao distribuido.
type TipoTransacao string

const (
	TipoCredito       TipoTransacao = "CREDITO"
	TipoSaque         TipoTransacao = "SAQUE"
	TipoEscrowLock    TipoTransacao = "ESCROW_LOCK"
	TipoEscrowRelease TipoTransacao = "ESCROW_RELEASE"
	TipoCancelamento  TipoTransacao = "CANCELAMENTO"
	TipoAvaliacao     TipoTransacao = "AVALIACAO"
)

// Transacao representa uma operacao assinada submetida ao consorcio.
type Transacao struct {
	ID         string          `json:"id"`
	Tipo       TipoTransacao   `json:"tipo"`
	Origem     string          `json:"origem"`     // Chave publica (hex) de quem originou a operacao
	Nonce      uint64          `json:"nonce"`      // Contador sequencial contra replay attack
	Timestamp  int64           `json:"timestamp"`  // Unix timestamp em segundos
	Payload    json.RawMessage `json:"payload"`    // Dados especificos da operacao
	Assinatura string          `json:"assinatura"` // Assinatura Ed25519 (hex) do autor
}

// PayloadCredito representa a entrada (deposito) de reais na carteira de um usuario.
type PayloadCredito struct {
	Destino string `json:"destino"` // Chave publica de quem recebe os reais
	Valor   int64  `json:"valor"`   // Quantidade em reais (sempre > 0)
	Motivo  string `json:"motivo"`  // Ex: "saldo-inicial" ou "deposito"
}

// PayloadSaque representa a retirada (saque) de reais da carteira de um usuario.
type PayloadSaque struct {
	Origem string `json:"origem"` // Chave publica de quem realiza o saque
	Valor  int64  `json:"valor"`  // Quantidade em reais (sempre > 0)
	Motivo string `json:"motivo"` // Ex: "saque"
}

// TrechoEscrow representa a parte de um motorista especifico dentro de um itinerario.
type TrechoEscrow struct {
	MotoristaPubKey string `json:"motorista_pub_key"` // Chave publica do motorista que vai dirigir
	EmpresaID       string `json:"empresa_id"`        // Empresa onde a carona foi publicada
	Valor           int64  `json:"valor"`             // Valor deste trecho em reais
}

// PayloadEscrowLock trava os reais do passageiro em custodia ate a viagem terminar.
type PayloadEscrowLock struct {
	ReservaID    string         `json:"reserva_id"`    // ID unico da reserva/itinerario
	ValorTotal   int64          `json:"valor_total"`   // Soma dos valores dos trechos
	Trechos      []TrechoEscrow `json:"trechos"`       // Motoristas e valores de cada trecho
	InicioViagem int64          `json:"inicio_viagem"` // Horario Unix previsto da viagem (para regra de cancelamento)
}

// PayloadEscrowRelease libera o valor travado no escrow para todos os motoristas.
type PayloadEscrowRelease struct {
	ReservaID string `json:"reserva_id"` // ID da reserva que foi concluida
}

// PayloadCancelamento aplica as regras de devolucao/retencao na propria rede.
type PayloadCancelamento struct {
	ReservaID string `json:"reserva_id"` // ID da reserva cancelada
	Motivo    string `json:"motivo"`     // Motivo do cancelamento
}

// PayloadAvaliacao registra avaliacoes, ausencias no embarque ou denuncias no ledger.
type PayloadAvaliacao struct {
	Alvo       string `json:"alvo"`       // Chave publica do usuario avaliado/denunciado
	ReservaID  string `json:"reserva_id"` // Prova que quem avalia participou dessa viagem
	Categoria  string `json:"categoria"`  // "AVALIACAO", "NO_SHOW" ou "DENUNCIA"
	Nota       int    `json:"nota"`       // 1 a 5 (para avaliacoes)
	Comentario string `json:"comentario"` // Texto livre
}

// DadosParaAssinar gera os bytes deterministicos da transacao para assinatura e verificacao.
// Compacta o JSON do Payload para que espacos ou indentacao nao invalidem a assinatura.
func (t Transacao) DadosParaAssinar() []byte {
	payloadCompacto := t.Payload
	var buf bytes.Buffer
	if json.Compact(&buf, t.Payload) == nil {
		payloadCompacto = buf.Bytes()
	}
	texto := fmt.Sprintf("%s|%s|%s|%d|%d|%s",
		t.ID,
		t.Tipo,
		t.Origem,
		t.Nonce,
		t.Timestamp,
		string(payloadCompacto),
	)
	return []byte(texto)
}
