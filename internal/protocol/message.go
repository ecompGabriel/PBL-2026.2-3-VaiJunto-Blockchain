package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// VersaoAtual identifica o formato do protocolo aceito por cliente e servidor.
const VersaoAtual = "1.0"

const (
	PerfilMotorista  = "motorista"
	PerfilPassageiro = "passageiro"
)

type Requisicao struct {
	// Cabeçalho comum de toda mensagem enviada ao servidor.
	// Dados permanece em JSON bruto até o servidor identificar a operação e
	// decodificá-lo na estrutura específica correspondente.
	Versao   string          `json:"versao"`
	ID       string          `json:"id"`
	Operacao string          `json:"operacao"`
	Dados    json.RawMessage `json:"dados"`
}

type Resposta struct {
	// Cabeçalho comum de toda resposta enviada ao cliente.
	Versao   string          `json:"versao"`
	ID       string          `json:"id"`
	Sucesso  bool            `json:"sucesso"`
	Codigo   string          `json:"codigo"`
	Mensagem string          `json:"mensagem"`
	Dados    json.RawMessage `json:"dados,omitempty"`
}

type RegistrarUsuario struct {
	// O perfil é validado no servidor; o cliente não pode se cadastrar com um
	// valor arbitrário e ganhar permissões inexistentes.
	UsuarioID string `json:"usuario_id"`
	Senha     string `json:"senha"`
	Perfil    string `json:"perfil"`
}

type IniciarSessao struct {
	UsuarioID string `json:"usuario_id"`
	Senha     string `json:"senha"`
}

type SessaoIniciada struct {
	UsuarioID    string `json:"usuario_id"`
	Perfil       string `json:"perfil"`
	ChavePublica string `json:"chave_publica,omitempty"`
	Saldo        int64  `json:"saldo,omitempty"`
}

type CriarCarona struct {
	// Corpo específico da operação criar_carona.
	ID              string   `json:"id"`
	HorarioSaida    string   `json:"horario_saida"`
	Rota            []string `json:"rota"`
	Capacidade      int      `json:"capacidade"`
	PrecosCentavos  []int64  `json:"precos_centavos"`
	DuracoesMinutos []int    `json:"duracoes_minutos"`
}

type BuscarItinerarios struct {
	// Corpo específico da operação buscar_itinerarios.
	Origem             string `json:"origem"`
	Destino            string `json:"destino"`
	QuantidadeAssentos int    `json:"quantidade_assentos"`
	DataDesejada       string `json:"data_desejada"`
}

type ItinerarioEncontrado struct {
	Origem             string             `json:"origem"`
	Destino            string             `json:"destino"`
	Trechos            []TrechoEncontrado `json:"trechos"`
	PrecoTotalCentavos int64              `json:"preco_total_centavos"`
}

type TrechoEncontrado struct {
	EmpresaID           string  `json:"empresa_id"`
	MotoristaID         string  `json:"motorista_id,omitempty"`
	MotoristaPubKey     string  `json:"motorista_pub_key,omitempty"`
	MediaNotaMotorista  float64 `json:"media_nota_motorista,omitempty"`
	TotalAvaliacoes     int     `json:"total_avaliacoes,omitempty"`
	CaronaID            string  `json:"carona_id"`
	Ordem               int     `json:"ordem"`
	Origem              string  `json:"origem"`
	Destino             string  `json:"destino"`
	PrecoCentavos       int64   `json:"preco_centavos"`
	AssentosDisponiveis int     `json:"assentos_disponiveis"`
	HorarioSaida        string  `json:"horario_saida"`
	HorarioChegada      string  `json:"horario_chegada"`
}

type ReferenciaTrecho struct {
	EmpresaID string `json:"empresa_id"`
	CaronaID  string `json:"carona_id"`
	Ordem     int    `json:"ordem"`
}

type ConfirmarReserva struct {
	// Corpo específico da operação confirmar_reserva.
	// Os trechos identificam a opção escolhida pelo passageiro na busca.
	IDReserva          string             `json:"id_reserva"`
	QuantidadeAssentos int                `json:"quantidade_assentos"`
	Trechos            []ReferenciaTrecho `json:"trechos"`
}

type CancelarReserva struct {
	// O passageiro é identificado pela sessão, portanto basta indicar a reserva.
	IDReserva string `json:"id_reserva"`
}

type CancelarCarona struct {
	// Também usa a identidade do motorista autenticado para verificar a posse.
	IDCarona string `json:"id_carona"`
}

type Reserva struct {
	// É a representação de saída: não expõe detalhes internos do domínio além
	// do necessário para o passageiro consultar ou cancelar a própria reserva.
	ID                 string             `json:"id"`
	PassageiroID       string             `json:"passageiro_id"`
	QuantidadeAssentos int                `json:"quantidade_assentos"`
	Status             string             `json:"status"`
	StatusEscrow       string             `json:"status_escrow,omitempty"`
	ValorTotalCentavos int64              `json:"valor_total_centavos,omitempty"`
	Trechos            []ReferenciaTrecho `json:"trechos"`
}

type PassageiroConfirmado struct {
	PassageiroID       string `json:"passageiro_id"`
	QuantidadeAssentos int    `json:"quantidade_assentos"`
}

type TrechoDoMotorista struct {
	Ordem               int                    `json:"ordem"`
	Origem              string                 `json:"origem"`
	Destino             string                 `json:"destino"`
	Capacidade          int                    `json:"capacidade"`
	AssentosDisponiveis int                    `json:"assentos_disponiveis"`
	HorarioSaida        string                 `json:"horario_saida"`
	HorarioChegada      string                 `json:"horario_chegada"`
	Passageiros         []PassageiroConfirmado `json:"passageiros"`
}

type CaronaDoMotorista struct {
	// É a visão de uma carona para o motorista, incluindo passageiros somente
	// dos trechos daquela carona.
	ID        string              `json:"id"`
	Cancelada bool                `json:"cancelada"`
	Trechos   []TrechoDoMotorista `json:"trechos"`
}

type DepositarTokens struct {
	Valor  int64  `json:"valor"`
	Motivo string `json:"motivo,omitempty"`
}

type SacarTokens struct {
	Valor  int64  `json:"valor"`
	Motivo string `json:"motivo,omitempty"`
}

type CarteiraUsuario struct {
	UsuarioID    string `json:"usuario_id"`
	ChavePublica string `json:"chave_publica"`
	Saldo        int64  `json:"saldo"`
	NonceAtual   uint64 `json:"nonce_atual"`
}

type ConcluirViagem struct {
	IDReserva string `json:"id_reserva"`
}

type RegistrarReputacao struct {
	IDReserva     string `json:"id_reserva"`
	AlvoUsuarioID string `json:"alvo_usuario_id,omitempty"`
	AlvoPubKey    string `json:"alvo_pub_key,omitempty"`
	Categoria     string `json:"categoria"`
	Nota          int    `json:"nota"`
	Comentario    string `json:"comentario"`
}

type ConsultarReputacao struct {
	UsuarioID    string `json:"usuario_id,omitempty"`
	ChavePublica string `json:"chave_publica,omitempty"`
}

type OcorrenciaReputacao struct {
	TransacaoID        string `json:"transacao_id"`
	BlocoIndex         int64  `json:"bloco_index"`
	EmpresaPropositora string `json:"empresa_propositora"`
	Categoria          string `json:"categoria"`
	AutorPubKey        string `json:"autor_pub_key"`
	AlvoPubKey         string `json:"alvo_pub_key"`
	ReservaID          string `json:"reserva_id"`
	Nota               int    `json:"nota"`
	Comentario         string `json:"comentario"`
	Timestamp          int64  `json:"timestamp"`
}

type ResumoReputacao struct {
	UsuarioID                 string                `json:"usuario_id,omitempty"`
	ChavePublica              string                `json:"chave_publica"`
	TotalAvaliacoes           int                   `json:"total_avaliacoes"`
	MediaNotas                float64               `json:"media_notas"`
	TotalAusencias            int                   `json:"total_ausencias"`
	TotalCancelamentosTardios int                   `json:"total_cancelamentos_tardios"`
	TotalDenuncias            int                   `json:"total_denuncias"`
	Registros                 []OcorrenciaReputacao `json:"registros"`
}

type AuditarLedger struct {
	ReservaID    string `json:"reserva_id,omitempty"`
	UsuarioID    string `json:"usuario_id,omitempty"`
	ChavePublica string `json:"chave_publica,omitempty"`
}

type RelatorioAuditoria struct {
	EmpresaID          string                `json:"empresa_id"`
	Altura             int64                 `json:"altura"`
	UltimoHash         string                `json:"ultimo_hash"`
	TotalTransacoes    int                   `json:"total_transacoes"`
	CadeiaIntegra      bool                  `json:"cadeia_integra"`
	QuorumAtivo        int                   `json:"quorum_ativo"`
	QuorumNecessario   int                   `json:"quorum_necessario"`
	ModoSomenteLeitura bool                  `json:"modo_somente_leitura"`
	EscrowStatus       string                `json:"escrow_status,omitempty"`
	EscrowValorTotal   int64                 `json:"escrow_valor_total,omitempty"`
	EscrowPassageiro   string                `json:"escrow_passageiro,omitempty"`
	SaldoUsuario       int64                 `json:"saldo_usuario,omitempty"`
	Ocorrencias        []OcorrenciaReputacao `json:"ocorrencias,omitempty"`
}

func DecodificarEstrito(dados []byte, destino any) error {
	// Além de decodificar, rejeita campos não previstos e outro JSON após o
	// primeiro valor. Isso evita aceitar mensagens ambíguas no protocolo.
	decodificador := json.NewDecoder(bytes.NewReader(dados))
	decodificador.DisallowUnknownFields()

	err := decodificador.Decode(destino)
	if err != nil {
		return err
	}

	err = decodificador.Decode(&struct{}{})
	if !errors.Is(err, io.EOF) {
		return errors.New("a mensagem contém dados JSON adicionais")
	}

	return nil
}
