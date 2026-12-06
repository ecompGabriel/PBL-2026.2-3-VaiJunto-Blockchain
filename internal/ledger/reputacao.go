package ledger

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// Categorias de eventos de reputacao armazenados nas transacoes TipoAvaliacao da cadeia.
	CategoriaAvaliacao = "AVALIACAO"
	CategoriaNoShow    = "NO_SHOW"
	CategoriaDenuncia  = "DENUNCIA"

	// CategoriaCancelamentoTardio identifica cancelamentos feitos apos o prazo gratuito do consorcio.
	CategoriaCancelamentoTardio = "CANCELAMENTO_TARDIO"

	NotaMinima = 1
	NotaMaxima = 5
)

// RegistroReputacao representa uma ocorrencia publica e imutavel extraida da blockchain.
// Como fica vinculado a chave publica do usuario (e nao a empresa), acompanha o historico em todo o consorcio.
type RegistroReputacao struct {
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
	Assinatura         string `json:"assinatura"`
}

// ResumoReputacao consolida os indicadores publicos de reputacao de um usuario a partir da cadeia.
type ResumoReputacao struct {
	UsuarioPubKey             string              `json:"usuario_pub_key"`
	TotalAvaliacoes           int                 `json:"total_avaliacoes"`
	MediaNotas                float64             `json:"media_notas"`
	TotalAusencias            int                 `json:"total_ausencias"`
	TotalCancelamentosTardios int                 `json:"total_cancelamentos_tardios"`
	TotalDenuncias            int                 `json:"total_denuncias"`
	Registros                 []RegistroReputacao `json:"registros"`
}

// CategoriaReputacaoValida verifica se a categoria informada e aceita para uma transacao TipoAvaliacao.
func CategoriaReputacaoValida(categoria string) bool {
	switch categoria {
	case CategoriaAvaliacao, CategoriaNoShow, CategoriaDenuncia:
		return true
	default:
		return false
	}
}

// NovaTransacaoReputacao cria e assina com Ed25519 uma transacao TipoAvaliacao pronta para entrar em bloco.
func NovaTransacaoReputacao(
	id string,
	chavesAutor ParChaves,
	nonce uint64,
	timestamp int64,
	alvoPubKey string,
	reservaID string,
	categoria string,
	nota int,
	comentario string,
) (Transacao, error) {
	id = strings.TrimSpace(id)
	alvoPubKey = strings.TrimSpace(alvoPubKey)
	reservaID = strings.TrimSpace(reservaID)
	categoria = strings.ToUpper(strings.TrimSpace(categoria))
	comentario = strings.TrimSpace(comentario)

	if id == "" {
		return Transacao{}, errors.New("o ID da transacao de reputacao e obrigatorio")
	}
	if strings.TrimSpace(chavesAutor.ChavePublica) == "" || strings.TrimSpace(chavesAutor.ChavePrivada) == "" {
		return Transacao{}, errors.New("chaves do autor obrigatorias para assinar reputacao")
	}
	if nonce == 0 {
		return Transacao{}, errors.New("nonce deve ser maior que zero")
	}
	if alvoPubKey == "" {
		return Transacao{}, errors.New("a chave publica do usuario alvo e obrigatoria")
	}
	if chavesAutor.ChavePublica == alvoPubKey {
		return Transacao{}, errors.New("um usuario nao pode registrar reputacao para si mesmo")
	}
	if reservaID == "" {
		return Transacao{}, errors.New("o ID da reserva e obrigatorio para comprovar participacao")
	}
	if !CategoriaReputacaoValida(categoria) {
		return Transacao{}, fmt.Errorf("categoria de reputacao invalida: %s", categoria)
	}

	switch categoria {
	case CategoriaAvaliacao:
		if nota < NotaMinima || nota > NotaMaxima {
			return Transacao{}, fmt.Errorf("a nota deve estar entre %d e %d", NotaMinima, NotaMaxima)
		}
	case CategoriaDenuncia:
		if nota != 0 {
			return Transacao{}, errors.New("denuncias nao devem possuir nota numerica")
		}
		if comentario == "" {
			return Transacao{}, errors.New("o comentario e obrigatorio em denuncias")
		}
	case CategoriaNoShow:
		if nota != 0 {
			return Transacao{}, errors.New("registros de ausencia no embarque nao devem possuir nota")
		}
	}

	if timestamp <= 0 {
		timestamp = time.Now().Unix()
	}

	payload := PayloadAvaliacao{
		Alvo:       alvoPubKey,
		ReservaID:  reservaID,
		Categoria:  categoria,
		Nota:       nota,
		Comentario: comentario,
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return Transacao{}, fmt.Errorf("erro ao serializar payload de reputacao: %w", err)
	}

	tx := Transacao{
		ID:        id,
		Tipo:      TipoAvaliacao,
		Origem:    chavesAutor.ChavePublica,
		Nonce:     nonce,
		Timestamp: timestamp,
		Payload:   payloadBytes,
	}

	if err := AssinarTransacao(&tx, chavesAutor.ChavePrivada); err != nil {
		return Transacao{}, fmt.Errorf("erro ao assinar transacao de reputacao: %w", err)
	}

	return tx, nil
}

// ValidarAvaliacaoNaCadeia verifica assinatura, participacao na reserva e bloqueia avaliacao duplicada.
func ValidarAvaliacaoNaCadeia(cadeia *Cadeia, tx Transacao) error {
	if cadeia == nil {
		return errors.New("cadeia nao pode ser nula")
	}
	if tx.Tipo != TipoAvaliacao {
		return fmt.Errorf("tipo de transacao invalido para reputacao: %s", tx.Tipo)
	}

	if err := cadeia.ValidarTransacao(tx); err != nil {
		return err
	}

	var p PayloadAvaliacao
	if err := json.Unmarshal(tx.Payload, &p); err != nil {
		return fmt.Errorf("payload de avaliacao invalido: %w", err)
	}
	if p.Categoria != CategoriaAvaliacao {
		return nil
	}

	return VerificarAvaliacaoDuplicada(cadeia, tx.Origem, p.Alvo, p.ReservaID)
}

// VerificarAvaliacaoDuplicada impede que o mesmo autor avalie o mesmo alvo mais de uma vez na mesma reserva.
func VerificarAvaliacaoDuplicada(cadeia *Cadeia, origemPubKey string, alvoPubKey string, reservaID string) error {
	if cadeia == nil {
		return errors.New("cadeia nao pode ser nula")
	}

	registros, err := ListarRegistrosReputacao(cadeia)
	if err != nil {
		return err
	}

	for _, reg := range registros {
		if reg.Categoria == CategoriaAvaliacao &&
			reg.AutorPubKey == origemPubKey &&
			reg.AlvoPubKey == alvoPubKey &&
			reg.ReservaID == reservaID {
			return fmt.Errorf("usuario ja avaliou este participante na reserva %s", reservaID)
		}
	}

	return nil
}

// ExtrairRegistrosReputacao varre os blocos e extrai avaliacoes, no-shows, denuncias e cancelamentos tardios.
func ExtrairRegistrosReputacao(blocos []Bloco) ([]RegistroReputacao, error) {
	escrowsPorReserva := make(map[string]PayloadEscrowLock)
	registros := make([]RegistroReputacao, 0)

	for _, bloco := range blocos {
		for _, tx := range bloco.Transacoes {
			switch tx.Tipo {
			case TipoEscrowLock:
				var p PayloadEscrowLock
				if err := json.Unmarshal(tx.Payload, &p); err != nil {
					return nil, fmt.Errorf("erro ao ler escrow_lock no bloco %d: %w", bloco.Index, err)
				}
				escrowsPorReserva[p.ReservaID] = p

			case TipoAvaliacao:
				var p PayloadAvaliacao
				if err := json.Unmarshal(tx.Payload, &p); err != nil {
					return nil, fmt.Errorf("erro ao ler avaliacao no bloco %d: %w", bloco.Index, err)
				}
				registros = append(registros, RegistroReputacao{
					TransacaoID:        tx.ID,
					BlocoIndex:         bloco.Index,
					EmpresaPropositora: bloco.EmpresasID,
					Categoria:          p.Categoria,
					AutorPubKey:        tx.Origem,
					AlvoPubKey:         p.Alvo,
					ReservaID:          p.ReservaID,
					Nota:               p.Nota,
					Comentario:         p.Comentario,
					Timestamp:          tx.Timestamp,
					Assinatura:         tx.Assinatura,
				})

			case TipoCancelamento:
				var p PayloadCancelamento
				if err := json.Unmarshal(tx.Payload, &p); err != nil {
					return nil, fmt.Errorf("erro ao ler cancelamento no bloco %d: %w", bloco.Index, err)
				}
				esc, existe := escrowsPorReserva[p.ReservaID]
				if !existe {
					continue
				}
				// Se cancelou com menos de 2h para o inicio da viagem, registra como cancelamento tardio do autor.
				if esc.InicioViagem-tx.Timestamp < PrazoCancelamentoGratuitoSegundos {
					registros = append(registros, RegistroReputacao{
						TransacaoID:        tx.ID,
						BlocoIndex:         bloco.Index,
						EmpresaPropositora: bloco.EmpresasID,
						Categoria:          CategoriaCancelamentoTardio,
						AutorPubKey:        tx.Origem,
						AlvoPubKey:         tx.Origem,
						ReservaID:          p.ReservaID,
						Comentario:         p.Motivo,
						Timestamp:          tx.Timestamp,
						Assinatura:         tx.Assinatura,
					})
				}
			}
		}
	}

	return registros, nil
}

// ListarRegistrosReputacao retorna todos os registros de reputacao presentes na cadeia local.
func ListarRegistrosReputacao(cadeia *Cadeia) ([]RegistroReputacao, error) {
	if cadeia == nil {
		return nil, errors.New("cadeia nao pode ser nula")
	}
	return ExtrairRegistrosReputacao(cadeia.ObterBlocos())
}

// ConsultarReputacao calcula o resumo e o historico publico completo vinculado a chave publica do usuario.
func ConsultarReputacao(cadeia *Cadeia, usuarioPubKey string) (ResumoReputacao, error) {
	usuarioPubKey = strings.TrimSpace(usuarioPubKey)
	if usuarioPubKey == "" {
		return ResumoReputacao{}, errors.New("a chave publica do usuario e obrigatoria")
	}

	todos, err := ListarRegistrosReputacao(cadeia)
	if err != nil {
		return ResumoReputacao{}, err
	}

	resumo := ResumoReputacao{
		UsuarioPubKey: usuarioPubKey,
		Registros:     make([]RegistroReputacao, 0),
	}

	var somaNotas int
	for _, reg := range todos {
		if reg.AlvoPubKey != usuarioPubKey {
			continue
		}
		resumo.Registros = append(resumo.Registros, reg)

		switch reg.Categoria {
		case CategoriaAvaliacao:
			resumo.TotalAvaliacoes++
			somaNotas += reg.Nota
		case CategoriaNoShow:
			resumo.TotalAusencias++
		case CategoriaCancelamentoTardio:
			resumo.TotalCancelamentosTardios++
		case CategoriaDenuncia:
			resumo.TotalDenuncias++
		}
	}

	if resumo.TotalAvaliacoes > 0 {
		resumo.MediaNotas = float64(somaNotas) / float64(resumo.TotalAvaliacoes)
	}

	return resumo, nil
}

// ConsultarReputacaoPorReserva retorna todas as ocorrencias de reputacao associadas a uma viagem especifica.
func ConsultarReputacaoPorReserva(cadeia *Cadeia, reservaID string) ([]RegistroReputacao, error) {
	reservaID = strings.TrimSpace(reservaID)
	if reservaID == "" {
		return nil, errors.New("o ID da reserva e obrigatorio")
	}

	todos, err := ListarRegistrosReputacao(cadeia)
	if err != nil {
		return nil, err
	}

	filtrados := make([]RegistroReputacao, 0)
	for _, reg := range todos {
		if reg.ReservaID == reservaID {
			filtrados = append(filtrados, reg)
		}
	}

	return filtrados, nil
}
