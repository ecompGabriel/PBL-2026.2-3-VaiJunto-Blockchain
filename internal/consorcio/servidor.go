package consorcio

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"vaijunto/internal/auth"
	"vaijunto/internal/domain"
	"vaijunto/internal/ledger"
	"vaijunto/internal/store"
)

// ServidorConsorcio gerencia os endpoints da API REST oferecida às outras empresas.
type ServidorConsorcio struct {
	empresaID string
	catalogo  *store.CatalogoCaronas
	consenso  *MotorConsenso
	usuarios  *auth.GerenciadorUsuarios
	roteador  *http.ServeMux
}

// NovoServidor cria e registra as rotas da API REST do consórcio.
func NovoServidor(empresaID string, catalogo *store.CatalogoCaronas) *ServidorConsorcio {
	servidor := &ServidorConsorcio{
		empresaID: empresaID,
		catalogo:  catalogo,
		roteador:  http.NewServeMux(),
	}

	servidor.registrarRotas()

	return servidor
}

// ConfigurarLedger associa o motor de consenso e o gerenciador de usuarios ao servidor REST.
func (s *ServidorConsorcio) ConfigurarLedger(consenso *MotorConsenso, usuarios *auth.GerenciadorUsuarios) {
	s.consenso = consenso
	s.usuarios = usuarios
}

// Handler devolve o manipulador HTTP pronto para ser usado por um http.Server.
func (s *ServidorConsorcio) Handler() http.Handler {
	return s.roteador
}

// registrarRotas mapeia os endpoints da API REST.
func (s *ServidorConsorcio) registrarRotas() {
	// Endpoint de busca de trechos
	s.roteador.HandleFunc("/api/v1/trechos", s.tratarListarTrechos)

	// Endpoints da transação 2PC
	s.roteador.HandleFunc("/api/v1/transacoes/preparar", s.tratarPreparar)
	s.roteador.HandleFunc("/api/v1/transacoes/", s.tratarTransacaoAcao)

	// Endpoints do consenso e consulta publica da blockchain
	s.roteador.HandleFunc("/api/v1/ledger/status", s.tratarLedgerStatus)
	s.roteador.HandleFunc("/api/v1/ledger/blocos", s.tratarLedgerBlocos)
	s.roteador.HandleFunc("/api/v1/ledger/propor", s.tratarLedgerPropor)
	s.roteador.HandleFunc("/api/v1/ledger/confirmar", s.tratarLedgerConfirmar)
	s.roteador.HandleFunc("/api/v1/ledger/abortar", s.tratarLedgerAbortar)
	s.roteador.HandleFunc("/api/v1/ledger/reputacao", s.tratarLedgerReputacao)
}

// tratarListarTrechos responde ao GET /api/v1/trechos com todos os trechos locais ativos.
func (s *ServidorConsorcio) tratarListarTrechos(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}

	trechosLocais := s.catalogo.ListarTrechos()
	dtos := make([]TrechoDTO, 0, len(trechosLocais))
	for _, t := range trechosLocais {
		dto := ConverterParaDTO(t)
		if dto.MotoristaID == "" {
			if carona, ok := s.catalogo.BuscarPorID(t.CaronaID); ok {
				dto.MotoristaID = carona.MotoristaID()
			}
		}
		if dto.MotoristaPubKey == "" && s.usuarios != nil && dto.MotoristaID != "" {
			if pub, err := s.usuarios.ObterChavePublica(dto.MotoristaID); err == nil {
				dto.MotoristaPubKey = pub
			}
		}
		dtos = append(dtos, dto)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(dtos)
}

// tratarPreparar atende ao POST /api/v1/transacoes/preparar (Fase 1 do 2PC)
func (s *ServidorConsorcio) tratarPreparar(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}

	var req PrepararReservaRequest
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: "payload inválido"})
		return
	}

	referencias := make([]domain.ReferenciaTrecho, 0, len(req.Trechos))
	for _, t := range req.Trechos {
		referencias = append(referencias, domain.ReferenciaTrecho{
			EmpresaID: t.EmpresaID,
			CaronaID:  t.CaronaID,
			Ordem:     t.Ordem,
		})
	}

	ttl := time.Duration(req.TTLMilissegundos) * time.Millisecond
	_, err = s.catalogo.PrepararReserva(req.TransacaoID, req.PassageiroID, req.QuantidadeAssentos, referencias, ttl)
	if err != nil {
		// Retorna conflito caso não haja disponibilidade ou ocorra erro
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: err.Error()})
		return
	}

	// Retorna confirmação de preparação com sucesso
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: true, Mensagem: "preparado com sucesso"})
}

// tratarTransacaoAcao atende /api/v1/transacoes/{id}/confirmar ou /api/v1/transacoes/{id}/cancelar
func (s *ServidorConsorcio) tratarTransacaoAcao(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}

	// Extrai ID e acao da URL: /api/v1/transacoes/{id}/{acao}
	partes := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(partes) != 5 {
		http.NotFound(w, r)
		return
	}

	idTransacao := partes[3]
	acao := partes[4]

	w.Header().Set("Content-Type", "application/json")

	switch acao {
	case "confirmar":
		_, err := s.catalogo.ConfirmarTransacao(idTransacao)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: err.Error()})
			return
		}
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: true, Mensagem: "transação confirmada"})

	case "cancelar":
		_ = s.catalogo.CancelarTransacao(idTransacao)
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: true, Mensagem: "transação cancelada"})

	default:
		http.NotFound(w, r)
	}
}

func (s *ServidorConsorcio) tratarLedgerStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	if s.consenso == nil {
		http.Error(w, "ledger não configurado neste nó", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(s.consenso.StatusLocal())
}

func (s *ServidorConsorcio) tratarLedgerBlocos(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	if s.consenso == nil || s.consenso.cadeia == nil {
		http.Error(w, "ledger não configurado neste nó", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(s.consenso.cadeia.ObterBlocos())
}

func (s *ServidorConsorcio) tratarLedgerPropor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	if s.consenso == nil {
		http.Error(w, "ledger não configurado neste nó", http.StatusServiceUnavailable)
		return
	}

	var req PropostaBlocoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(VotoBlocoResponse{
			EmpresaID: s.empresaID,
			Aprovado:  false,
			Motivo:    "payload de proposta inválido",
		})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	statusLocal := s.consenso.StatusLocal()
	if err := s.consenso.ReceberPropostaBloco(req.Bloco); err != nil {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(VotoBlocoResponse{
			EmpresaID:   s.empresaID,
			Aprovado:    false,
			Motivo:      err.Error(),
			AlturaAtual: statusLocal.Altura,
		})
		return
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(VotoBlocoResponse{
		EmpresaID:   s.empresaID,
		Aprovado:    true,
		AlturaAtual: statusLocal.Altura,
	})
}

func (s *ServidorConsorcio) tratarLedgerConfirmar(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	if s.consenso == nil {
		http.Error(w, "ledger não configurado neste nó", http.StatusServiceUnavailable)
		return
	}

	var req ConfirmacaoBlocoRequest
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: "payload inválido"})
		return
	}

	if err := s.consenso.ReceberConfirmacaoBloco(req); err != nil {
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: err.Error()})
		return
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: true, Mensagem: "bloco confirmado no ledger"})
}

func (s *ServidorConsorcio) tratarLedgerAbortar(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	if s.consenso == nil {
		http.Error(w, "ledger não configurado neste nó", http.StatusServiceUnavailable)
		return
	}

	var req ConfirmacaoBlocoRequest
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: "payload inválido"})
		return
	}

	s.consenso.ReceberAbortBloco(req.HashBloco)
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: true, Mensagem: "proposta abortada"})
}

func (s *ServidorConsorcio) tratarLedgerReputacao(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "método não permitido", http.StatusMethodNotAllowed)
		return
	}
	if s.consenso == nil || s.consenso.cadeia == nil {
		http.Error(w, "ledger não configurado neste nó", http.StatusServiceUnavailable)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	pubKey := strings.TrimSpace(r.URL.Query().Get("pub_key"))
	if pubKey == "" {
		pubKey = strings.TrimSpace(r.URL.Query().Get("chave"))
	}
	reservaID := strings.TrimSpace(r.URL.Query().Get("reserva_id"))
	if reservaID == "" {
		reservaID = strings.TrimSpace(r.URL.Query().Get("reserva"))
	}

	if pubKey != "" {
		resumo, err := ledger.ConsultarReputacao(s.consenso.cadeia, pubKey)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: err.Error()})
			return
		}
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(resumo)
		return
	}

	if reservaID != "" {
		registros, err := ledger.ConsultarReputacaoPorReserva(s.consenso.cadeia, reservaID)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: err.Error()})
			return
		}
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(registros)
		return
	}

	registros, err := ledger.ListarRegistrosReputacao(s.consenso.cadeia)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(RespostaTransacao{Sucesso: false, Mensagem: err.Error()})
		return
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(registros)
}
