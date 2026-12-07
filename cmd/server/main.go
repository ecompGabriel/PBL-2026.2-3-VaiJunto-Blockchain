package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vaijunto/internal/auth"
	"vaijunto/internal/config"
	"vaijunto/internal/consorcio"
	"vaijunto/internal/domain"
	"vaijunto/internal/ledger"
	"vaijunto/internal/protocol"
	"vaijunto/internal/search"
	"vaijunto/internal/store"
)

const (
	tamanhoMaximoMensagem = 64 * 1024
	tempoMaximoEscrita    = 10 * time.Second
)

type contextoServidor struct {
	config      *config.Config
	catalogo    *store.CatalogoCaronas
	usuarios    *auth.GerenciadorUsuarios
	clienteHTTP *consorcio.ClienteConsorcio
	coordenador *consorcio.CoordenadorTransacao
	cadeia      *ledger.Cadeia
	consenso    *consorcio.MotorConsenso
}

type sessaoConexao struct {
	UsuarioID string
	Perfil    string
}

func main() {
	cfg, err := config.Carregar()
	if err != nil {
		// Se não houver VAIJUNTO_EMPRESA_ID definida, usa valores de fallback padrão para testes locais
		cfg = &config.Config{
			EmpresaID:  "empresa-1",
			TCPListen:  config.PortaTCPPadrao,
			RESTListen: config.PortaRESTPadrao,
			Parceiros:  make(map[string]config.Parceiro),
		}
	}

	caminhoSnapshot := fmt.Sprintf("dados/%s.json", cfg.EmpresaID)
	caminhoUsuarios := fmt.Sprintf("dados/%s_usuarios.json", cfg.EmpresaID)
	caminhoLedger := fmt.Sprintf("dados/%s_ledger.json", cfg.EmpresaID)
	caminhoChavesEmpresa := fmt.Sprintf("dados/%s_chaves.json", cfg.EmpresaID)

	catalogo := store.NovoCatalogoComPersistencia(caminhoSnapshot)
	usuarios := auth.NovoGerenciadorUsuariosComPersistencia(caminhoUsuarios)
	chavesEmpresa := carregarOuGerarChavesEmpresa(caminhoChavesEmpresa)

	cadeia, err := ledger.NovaCadeia(caminhoLedger)
	if err != nil {
		log.Printf("[%s] ALERTA DE INTEGRIDADE: ledger local inválido ou adulterado (%v); reiniciando do bloco inicial para sincronizar", cfg.EmpresaID, err)
		_ = os.Remove(caminhoLedger)
		cadeia, err = ledger.NovaCadeia(caminhoLedger)
		if err != nil {
			log.Fatalf("[%s] erro fatal ao inicializar ledger: %v", cfg.EmpresaID, err)
		}
	}

	servidorREST := consorcio.NovoServidor(cfg.EmpresaID, catalogo)
	clienteREST := consorcio.NovoCliente(cfg.Parceiros, nil)
	coordenador := consorcio.NovoCoordenadorTransacao(cfg.EmpresaID, catalogo, cfg.Parceiros, nil)
	motorConsenso := consorcio.NovoMotorConsenso(cfg.EmpresaID, chavesEmpresa, cadeia, cfg.Parceiros, nil, nil)

	servidorREST.ConfigurarLedger(motorConsenso, usuarios)
	coordenador.ConfigurarConsenso(motorConsenso)

	ctxServidor := &contextoServidor{
		config:      cfg,
		catalogo:    catalogo,
		usuarios:    usuarios,
		clienteHTTP: clienteREST,
		coordenador: coordenador,
		cadeia:      cadeia,
		consenso:    motorConsenso,
	}

	// 1. Inicia o Servidor REST para comunicação interempresas e consenso da blockchain
	go func() {
		log.Printf("[%s] API REST do consórcio ouvindo em %s", cfg.EmpresaID, cfg.RESTListen)
		if err := http.ListenAndServe(cfg.RESTListen, servidorREST.Handler()); err != nil && err != http.ErrServerClosed {
			log.Fatalf("[%s] erro no servidor REST: %v", cfg.EmpresaID, err)
		}
	}()

	// Sincroniza a blockchain com os parceiros após subir a API REST
	go sincronizarInicialComRede(cfg.EmpresaID, motorConsenso)

	// 2. Inicia o Servidor TCP para motoristas e passageiros locais
	listener, err := net.Listen("tcp", cfg.TCPListen)
	if err != nil {
		log.Fatalf("[%s] não foi possível iniciar o servidor TCP: %v", cfg.EmpresaID, err)
	}
	defer listener.Close()

	log.Printf("[%s] servidor TCP para clientes locais ouvindo em %s", cfg.EmpresaID, cfg.TCPListen)

	for {
		conexao, err := listener.Accept()
		if err != nil {
			log.Printf("[%s] erro ao aceitar conexão: %v", cfg.EmpresaID, err)
			continue
		}

		go tratarConexao(conexao, ctxServidor)
	}
}

func carregarOuGerarChavesEmpresa(caminho string) ledger.ParChaves {
	if dados, err := os.ReadFile(caminho); err == nil {
		var par ledger.ParChaves
		if json.Unmarshal(dados, &par) == nil && par.ChavePublica != "" && par.ChavePrivada != "" {
			return par
		}
	}

	par, err := ledger.GerarParChaves()
	if err != nil {
		return ledger.ParChaves{}
	}

	_ = os.MkdirAll(filepath.Dir(caminho), 0755)
	if dados, err := json.MarshalIndent(par, "", "  "); err == nil {
		_ = os.WriteFile(caminho, dados, 0600)
	}
	return par
}

func sincronizarInicialComRede(empresaID string, consenso *consorcio.MotorConsenso) {
	if consenso == nil {
		return
	}
	for tentativa := 0; tentativa < 5; tentativa++ {
		time.Sleep(time.Second)
		atualizada, origem, err := consenso.SincronizarComRede(context.Background())
		if err == nil && atualizada {
			log.Printf("[%s] cadeia sincronizada na inicialização a partir de %s", empresaID, origem)
			return
		}
	}
}

func tratarConexao(
	conexao net.Conn,
	ctxSrv *contextoServidor,
) {
	defer conexao.Close()

	leitor := bufio.NewScanner(conexao)
	leitor.Buffer(make([]byte, 4096), tamanhoMaximoMensagem)
	sessao := sessaoConexao{}

	for {
		if !leitor.Scan() {
			break
		}

		var requisicao protocol.Requisicao
		err := protocol.DecodificarEstrito(leitor.Bytes(), &requisicao)
		if err != nil {
			enviarResposta(conexao, respostaErro("", "mensagem_invalida", "requisição JSON inválida"))
			continue
		}

		resposta := tratarRequisicao(requisicao, &sessao, ctxSrv)
		if !enviarResposta(conexao, resposta) {
			return
		}
	}
}

func tratarRequisicao(
	requisicao protocol.Requisicao,
	sessao *sessaoConexao,
	ctxSrv *contextoServidor,
) protocol.Resposta {
	if requisicao.Versao != protocol.VersaoAtual {
		return respostaErro(
			requisicao.ID,
			"versao_incompativel",
			"versão do protocolo não suportada pelo servidor",
		)
	}

	if requisicao.Operacao == "registrar_usuario" {
		return tratarRegistrarUsuario(requisicao, sessao, ctxSrv)
	}
	if requisicao.Operacao == "iniciar_sessao" {
		return tratarIniciarSessao(requisicao, sessao, ctxSrv)
	}

	if sessao.UsuarioID == "" {
		return respostaErro(
			requisicao.ID,
			"sessao_nao_iniciada",
			"é necessário iniciar sessão para realizar esta operação",
		)
	}

	switch requisicao.Operacao {
	case "criar_carona":
		if sessao.Perfil != protocol.PerfilMotorista {
			return respostaErro(requisicao.ID, "perfil_nao_autorizado", "operação exclusiva do motorista")
		}
		return tratarCriarCarona(requisicao, ctxSrv.catalogo, ctxSrv.config.EmpresaID, sessao.UsuarioID)

	case "listar_caronas_motorista":
		if sessao.Perfil != protocol.PerfilMotorista {
			return respostaErro(requisicao.ID, "perfil_nao_autorizado", "operação exclusiva do motorista")
		}
		return tratarListarCaronasMotorista(requisicao, ctxSrv.catalogo, sessao.UsuarioID)

	case "cancelar_carona":
		if sessao.Perfil != protocol.PerfilMotorista {
			return respostaErro(requisicao.ID, "perfil_nao_autorizado", "operação exclusiva do motorista")
		}
		return tratarCancelarCarona(requisicao, ctxSrv, sessao.UsuarioID)

	case "buscar_itinerarios":
		if sessao.Perfil != protocol.PerfilPassageiro {
			return respostaErro(requisicao.ID, "perfil_nao_autorizado", "operação exclusiva do passageiro")
		}
		return tratarBuscarItinerarios(requisicao, ctxSrv)

	case "confirmar_reserva":
		if sessao.Perfil != protocol.PerfilPassageiro {
			return respostaErro(requisicao.ID, "perfil_nao_autorizado", "operação exclusiva do passageiro")
		}
		return tratarConfirmarReserva(requisicao, ctxSrv, sessao.UsuarioID)

	case "consultar_reservas":
		if sessao.Perfil != protocol.PerfilPassageiro {
			return respostaErro(requisicao.ID, "perfil_nao_autorizado", "operação exclusiva do passageiro")
		}
		return tratarConsultarReservas(requisicao, ctxSrv, sessao.UsuarioID)

	case "cancelar_reserva":
		if sessao.Perfil != protocol.PerfilPassageiro {
			return respostaErro(requisicao.ID, "perfil_nao_autorizado", "operação exclusiva do passageiro")
		}
		return tratarCancelarReserva(requisicao, ctxSrv, sessao.UsuarioID)

	case "depositar_tokens", "depositar_reais":
		return tratarDepositarTokens(requisicao, ctxSrv, sessao.UsuarioID)

	case "sacar_tokens", "sacar_reais":
		return tratarSacarTokens(requisicao, ctxSrv, sessao.UsuarioID)

	case "consultar_carteira":
		return tratarConsultarCarteira(requisicao, ctxSrv, sessao.UsuarioID)

	case "concluir_viagem":
		if sessao.Perfil != protocol.PerfilPassageiro {
			return respostaErro(requisicao.ID, "perfil_nao_autorizado", "operação exclusiva do passageiro")
		}
		return tratarConcluirViagem(requisicao, ctxSrv, sessao.UsuarioID)

	case "registrar_reputacao":
		return tratarRegistrarReputacao(requisicao, ctxSrv, sessao.UsuarioID)

	case "consultar_reputacao":
		return tratarConsultarReputacao(requisicao, ctxSrv, sessao.UsuarioID)

	case "auditar_ledger":
		return tratarAuditarLedger(requisicao, ctxSrv, sessao.UsuarioID)

	default:
		return respostaErro(requisicao.ID, "operacao_desconhecida", "operação desconhecida")
	}
}

func tratarRegistrarUsuario(
	requisicao protocol.Requisicao,
	sessao *sessaoConexao,
	ctxSrv *contextoServidor,
) protocol.Resposta {
	var dados protocol.RegistrarUsuario
	err := protocol.DecodificarEstrito(requisicao.Dados, &dados)
	if err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados de cadastro inválidos")
	}

	err = ctxSrv.usuarios.Registrar(dados.UsuarioID, dados.Senha, dados.Perfil)
	if err != nil {
		return respostaErro(requisicao.ID, "cadastro_recusado", err.Error())
	}

	sessao.UsuarioID = dados.UsuarioID
	sessao.Perfil = dados.Perfil

	pubKey, _ := ctxSrv.usuarios.ObterChavePublica(dados.UsuarioID)
	var saldo int64
	if ctxSrv.cadeia != nil && pubKey != "" {
		saldo = ctxSrv.cadeia.ObterSaldo(pubKey)
	}

	return respostaSucesso(
		requisicao.ID,
		"usuário cadastrado com sucesso",
		protocol.SessaoIniciada{
			UsuarioID:    dados.UsuarioID,
			Perfil:       dados.Perfil,
			ChavePublica: pubKey,
			Saldo:        saldo,
		},
	)
}

func tratarIniciarSessao(
	requisicao protocol.Requisicao,
	sessao *sessaoConexao,
	ctxSrv *contextoServidor,
) protocol.Resposta {
	var dados protocol.IniciarSessao
	err := protocol.DecodificarEstrito(requisicao.Dados, &dados)
	if err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "credenciais inválidas")
	}

	perfil, err := ctxSrv.usuarios.Autenticar(dados.UsuarioID, dados.Senha)
	if err != nil {
		return respostaErro(requisicao.ID, "autenticacao_falhou", err.Error())
	}

	sessao.UsuarioID = dados.UsuarioID
	sessao.Perfil = perfil

	pubKey, _ := ctxSrv.usuarios.ObterChavePublica(dados.UsuarioID)
	var saldo int64
	if ctxSrv.cadeia != nil && pubKey != "" {
		saldo = ctxSrv.cadeia.ObterSaldo(pubKey)
	}

	return respostaSucesso(
		requisicao.ID,
		"sessão iniciada com sucesso",
		protocol.SessaoIniciada{
			UsuarioID:    dados.UsuarioID,
			Perfil:       perfil,
			ChavePublica: pubKey,
			Saldo:        saldo,
		},
	)
}

func tratarCriarCarona(
	requisicao protocol.Requisicao,
	catalogo *store.CatalogoCaronas,
	empresaID string,
	motoristaID string,
) protocol.Resposta {
	var dados protocol.CriarCarona
	err := protocol.DecodificarEstrito(requisicao.Dados, &dados)
	if err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados da carona inválidos")
	}

	horarioSaida, err := time.Parse(time.RFC3339, dados.HorarioSaida)
	if err != nil {
		return respostaErro(requisicao.ID, "horario_invalido", "horário de saída inválido")
	}

	carona, err := domain.NovaCarona(
		empresaID,
		dados.ID,
		motoristaID,
		horarioSaida,
		dados.Rota,
		dados.Capacidade,
		dados.PrecosCentavos,
		dados.DuracoesMinutos,
	)
	if err != nil {
		return respostaErro(requisicao.ID, "carona_invalida", err.Error())
	}

	err = catalogo.Adicionar(carona)
	if err != nil {
		return respostaErro(requisicao.ID, "carona_recusada", err.Error())
	}

	return respostaSucesso(requisicao.ID, "carona criada com sucesso", nil)
}

func tratarListarCaronasMotorista(
	requisicao protocol.Requisicao,
	catalogo *store.CatalogoCaronas,
	motoristaID string,
) protocol.Resposta {
	caronas := catalogo.ListarCaronasDoMotorista(motoristaID)

	resultados := make([]protocol.CaronaDoMotorista, 0, len(caronas))
	for _, carona := range caronas {
		trechos := make([]protocol.TrechoDoMotorista, 0, len(carona.Trechos))
		for _, trecho := range carona.Trechos {
			passageiros := make([]protocol.PassageiroConfirmado, 0, len(trecho.Passageiros))
			for _, p := range trecho.Passageiros {
				passageiros = append(passageiros, protocol.PassageiroConfirmado{
					PassageiroID:       p.PassageiroID,
					QuantidadeAssentos: p.QuantidadeAssentos,
				})
			}

			trechos = append(trechos, protocol.TrechoDoMotorista{
				Ordem:               trecho.Trecho.Ordem,
				Origem:              trecho.Trecho.Origem,
				Destino:             trecho.Trecho.Destino,
				Capacidade:          trecho.Trecho.Capacidade,
				AssentosDisponiveis: trecho.Trecho.AssentosDisponiveis,
				HorarioSaida:        trecho.Trecho.HorarioSaida.Format(time.RFC3339),
				HorarioChegada:      trecho.Trecho.HorarioChegada.Format(time.RFC3339),
				Passageiros:         passageiros,
			})
		}

		resultados = append(resultados, protocol.CaronaDoMotorista{
			ID:        carona.ID,
			Cancelada: carona.Cancelada,
			Trechos:   trechos,
		})
	}

	return respostaSucesso(requisicao.ID, "caronas do motorista consultadas", resultados)
}

func tratarCancelarCarona(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	motoristaID string,
) protocol.Resposta {
	var dados protocol.CancelarCarona
	err := protocol.DecodificarEstrito(requisicao.Dados, &dados)
	if err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados do cancelamento inválidos")
	}

	reservasAfetadas, err := ctxSrv.catalogo.CancelarCaronaComReservas(dados.IDCarona, motoristaID)
	if err != nil {
		return respostaErro(requisicao.ID, "cancelamento_recusado", err.Error())
	}

	var chavesMotorista ledger.ParChaves
	if ctxSrv.consenso != nil && ctxSrv.cadeia != nil {
		chavesMotorista, _ = ctxSrv.usuarios.ObterChaves(motoristaID)
	}

	for _, r := range reservasAfetadas {
		if ctxSrv.consenso != nil && ctxSrv.cadeia != nil && chavesMotorista.ChavePrivada != "" {
			if esc, ok := ctxSrv.cadeia.ObterEscrow(r.ID); ok && esc.Status == ledger.EscrowTravado {
				_ = submeterCancelamentoLedger(context.Background(), ctxSrv, chavesMotorista, r.ID, "carona cancelada pelo motorista")
			}
		}
		ctxSrv.coordenador.PropagarCancelamento(context.Background(), r.ID, r.Trechos())
	}

	return respostaSucesso(requisicao.ID, "carona cancelada com sucesso", nil)
}

func tratarBuscarItinerarios(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
) protocol.Resposta {
	var dados protocol.BuscarItinerarios
	err := protocol.DecodificarEstrito(requisicao.Dados, &dados)
	if err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados da busca inválidos")
	}
	dataDesejada, err := time.Parse(time.RFC3339, dados.DataDesejada)
	if err != nil {
		return respostaErro(requisicao.ID, "data_invalida", "data desejada inválida")
	}

	// 1. Busca trechos locais e completa os dados do motorista
	trechosTotais := ctxSrv.catalogo.ListarTrechos()
	for i := range trechosTotais {
		if trechosTotais[i].MotoristaID == "" {
			if carona, ok := ctxSrv.catalogo.BuscarPorID(trechosTotais[i].CaronaID); ok {
				trechosTotais[i].MotoristaID = carona.MotoristaID()
			}
		}
		if trechosTotais[i].MotoristaPubKey == "" && trechosTotais[i].MotoristaID != "" && ctxSrv.usuarios != nil {
			if pub, err := ctxSrv.usuarios.ObterChavePublica(trechosTotais[i].MotoristaID); err == nil {
				trechosTotais[i].MotoristaPubKey = pub
			}
		}
	}

	// 2. Busca trechos remotos das parceiras via REST
	trechosRemotos, _ := ctxSrv.clienteHTTP.BuscarTrechosEmTodasParceiras(context.Background())
	trechosTotais = append(trechosTotais, trechosRemotos...)

	// 3. Monta grafo temporário com trechos locais + remotos e executa DFS
	itinerarios, err := search.BuscarItinerarios(
		trechosTotais,
		dados.Origem,
		dados.Destino,
		dados.QuantidadeAssentos,
		dataDesejada,
	)
	if err != nil {
		return respostaErro(requisicao.ID, "busca_invalida", err.Error())
	}

	resultados := make([]protocol.ItinerarioEncontrado, 0, len(itinerarios))
	for _, itinerario := range itinerarios {
		trechos := make([]protocol.TrechoEncontrado, 0, len(itinerario.Trechos))
		for _, trecho := range itinerario.Trechos {
			var mediaNota float64
			var totalAvaliacoes int
			if ctxSrv.cadeia != nil && trecho.MotoristaPubKey != "" {
				if rep, err := ledger.ConsultarReputacao(ctxSrv.cadeia, trecho.MotoristaPubKey); err == nil {
					mediaNota = rep.MediaNotas
					totalAvaliacoes = rep.TotalAvaliacoes
				}
			}

			trechos = append(trechos, protocol.TrechoEncontrado{
				EmpresaID:           trecho.EmpresaID,
				MotoristaID:         trecho.MotoristaID,
				MotoristaPubKey:     trecho.MotoristaPubKey,
				MediaNotaMotorista:  mediaNota,
				TotalAvaliacoes:     totalAvaliacoes,
				CaronaID:            trecho.CaronaID,
				Ordem:               trecho.Ordem,
				Origem:              trecho.Origem,
				Destino:             trecho.Destino,
				PrecoCentavos:       trecho.PrecoCentavos,
				AssentosDisponiveis: trecho.AssentosDisponiveis,
				HorarioSaida:        trecho.HorarioSaida.Format(time.RFC3339),
				HorarioChegada:      trecho.HorarioChegada.Format(time.RFC3339),
			})
		}

		resultados = append(resultados, protocol.ItinerarioEncontrado{
			Origem:             itinerario.Origem,
			Destino:            itinerario.Destino,
			Trechos:            trechos,
			PrecoTotalCentavos: itinerario.PrecoTotalCentavos,
		})
	}

	mensagem := "itinerários encontrados"
	if len(resultados) == 0 {
		mensagem = "nenhum itinerário encontrado"
	}

	return respostaSucesso(requisicao.ID, mensagem, resultados)
}

func tratarConfirmarReserva(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	passageiroID string,
) protocol.Resposta {
	var dados protocol.ConfirmarReserva
	err := protocol.DecodificarEstrito(requisicao.Dados, &dados)
	if err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados da reserva inválidos")
	}

	referencias := make([]domain.ReferenciaTrecho, 0, len(dados.Trechos))
	for _, trecho := range dados.Trechos {
		empID := trecho.EmpresaID
		if empID == "" {
			empID = ctxSrv.config.EmpresaID
		}
		referencias = append(referencias, domain.ReferenciaTrecho{
			EmpresaID: empID,
			CaronaID:  trecho.CaronaID,
			Ordem:     trecho.Ordem,
		})
	}

	var infoEscrow *consorcio.InfoPagamentoEscrow
	if ctxSrv.consenso != nil && ctxSrv.cadeia != nil {
		infoEscrow, err = montarInfoEscrowReserva(context.Background(), ctxSrv, passageiroID, dados.QuantidadeAssentos, referencias)
		if err != nil {
			return respostaErro(requisicao.ID, "reserva_nao_confirmada", err.Error())
		}
	}

	// Executa o Two-Phase Commit distribuído com bloqueio no ledger entre Prepare e Commit
	reserva, err := ctxSrv.coordenador.ReservarItinerarioComEscrow(
		context.Background(),
		dados.IDReserva,
		passageiroID,
		dados.QuantidadeAssentos,
		referencias,
		infoEscrow,
	)
	if err != nil {
		return respostaErro(requisicao.ID, "reserva_nao_confirmada", err.Error())
	}

	trechosResposta := make([]protocol.ReferenciaTrecho, 0, len(reserva.Trechos()))
	for _, trecho := range reserva.Trechos() {
		trechosResposta = append(trechosResposta, protocol.ReferenciaTrecho{
			EmpresaID: trecho.EmpresaID,
			CaronaID:  trecho.CaronaID,
			Ordem:     trecho.Ordem,
		})
	}

	respReserva := protocol.Reserva{
		ID:                 reserva.ID,
		PassageiroID:       reserva.PassageiroID,
		QuantidadeAssentos: reserva.QuantidadeAssentos,
		Status:             string(reserva.Status),
		Trechos:            trechosResposta,
	}
	if ctxSrv.cadeia != nil {
		if esc, existe := ctxSrv.cadeia.ObterEscrow(reserva.ID); existe {
			respReserva.StatusEscrow = string(esc.Status)
			respReserva.ValorTotalCentavos = esc.ValorTotal * 100
		}
	}

	return respostaSucesso(
		requisicao.ID,
		"reserva confirmada com sucesso",
		respReserva,
	)
}

func precoCentavosParaReais(precoCentavos int64) int64 {
	if precoCentavos >= 100 {
		return (precoCentavos + 99) / 100
	}
	return precoCentavos
}

func montarInfoEscrowReserva(
	ctx context.Context,
	ctxSrv *contextoServidor,
	passageiroID string,
	quantidadeAssentos int,
	referencias []domain.ReferenciaTrecho,
) (*consorcio.InfoPagamentoEscrow, error) {
	chavesPassageiro, err := ctxSrv.usuarios.ObterChaves(passageiroID)
	if err != nil {
		return nil, fmt.Errorf("chaves da carteira do passageiro não encontradas: %w", err)
	}

	var trechosRemotos []domain.Trecho
	precisaRemoto := false
	for _, ref := range referencias {
		if ref.EmpresaID != ctxSrv.config.EmpresaID {
			precisaRemoto = true
			break
		}
	}
	if precisaRemoto && ctxSrv.clienteHTTP != nil {
		trechosRemotos, _ = ctxSrv.clienteHTTP.BuscarTrechosEmTodasParceiras(ctx)
	}

	trechosEscrow := make([]ledger.TrechoEscrow, 0, len(referencias))
	var valorTotal int64
	var inicioViagem int64

	for _, ref := range referencias {
		trecho, motoristaID, err := localizarTrechoEProprietario(ctxSrv, ref, trechosRemotos)
		if err != nil {
			return nil, err
		}

		pubMotorista := trecho.MotoristaPubKey
		if pubMotorista == "" && motoristaID != "" {
			pubMotorista, _ = ctxSrv.usuarios.ObterChavePublica(motoristaID)
		}
		if pubMotorista == "" {
			return nil, fmt.Errorf("chave pública do motorista não encontrada para a carona %s", ref.CaronaID)
		}

		valorTrecho := precoCentavosParaReais(trecho.PrecoCentavos) * int64(quantidadeAssentos)
		if valorTrecho <= 0 {
			return nil, fmt.Errorf("preço inválido no trecho %d da carona %s", ref.Ordem, ref.CaronaID)
		}

		trechosEscrow = append(trechosEscrow, ledger.TrechoEscrow{
			MotoristaPubKey: pubMotorista,
			EmpresaID:       ref.EmpresaID,
			Valor:           valorTrecho,
		})
		valorTotal += valorTrecho

		saidaUnix := trecho.HorarioSaida.Unix()
		if inicioViagem == 0 || (saidaUnix > 0 && saidaUnix < inicioViagem) {
			inicioViagem = saidaUnix
		}
	}

	if inicioViagem <= 0 {
		inicioViagem = time.Now().Add(24 * time.Hour).Unix()
	}

	return &consorcio.InfoPagamentoEscrow{
		ChavesPassageiro: chavesPassageiro,
		Nonce:            ctxSrv.cadeia.ObterNonce(chavesPassageiro.ChavePublica) + 1,
		ValorTotal:       valorTotal,
		Trechos:          trechosEscrow,
		InicioViagem:     inicioViagem,
	}, nil
}

func localizarTrechoEProprietario(
	ctxSrv *contextoServidor,
	ref domain.ReferenciaTrecho,
	trechosRemotos []domain.Trecho,
) (domain.Trecho, string, error) {
	if ref.EmpresaID == ctxSrv.config.EmpresaID {
		carona, existe := ctxSrv.catalogo.BuscarPorID(ref.CaronaID)
		if !existe {
			return domain.Trecho{}, "", fmt.Errorf("carona local %s não encontrada", ref.CaronaID)
		}
		for _, t := range carona.Trechos() {
			if t.Ordem == ref.Ordem {
				return t, carona.MotoristaID(), nil
			}
		}
		return domain.Trecho{}, "", fmt.Errorf("trecho %d não encontrado na carona %s", ref.Ordem, ref.CaronaID)
	}

	for _, t := range trechosRemotos {
		if t.EmpresaID == ref.EmpresaID && t.CaronaID == ref.CaronaID && t.Ordem == ref.Ordem {
			return t, t.MotoristaID, nil
		}
	}
	return domain.Trecho{}, "", fmt.Errorf("trecho remoto %s/%s#%d não localizado para cálculo do pagamento", ref.EmpresaID, ref.CaronaID, ref.Ordem)
}

func tratarConsultarReservas(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	passageiroID string,
) protocol.Resposta {
	reservas := ctxSrv.catalogo.ListarReservasDoPassageiro(passageiroID)

	resultados := make([]protocol.Reserva, 0, len(reservas))
	for _, reserva := range reservas {
		trechos := make([]protocol.ReferenciaTrecho, 0, len(reserva.Trechos()))
		for _, trecho := range reserva.Trechos() {
			trechos = append(trechos, protocol.ReferenciaTrecho{
				EmpresaID: trecho.EmpresaID,
				CaronaID:  trecho.CaronaID,
				Ordem:     trecho.Ordem,
			})
		}

		item := protocol.Reserva{
			ID:                 reserva.ID,
			PassageiroID:       reserva.PassageiroID,
			QuantidadeAssentos: reserva.QuantidadeAssentos,
			Status:             string(reserva.Status),
			Trechos:            trechos,
		}
		if ctxSrv.cadeia != nil {
			if esc, existe := ctxSrv.cadeia.ObterEscrow(reserva.ID); existe {
				item.StatusEscrow = string(esc.Status)
				item.ValorTotalCentavos = esc.ValorTotal * 100
			}
		}

		resultados = append(resultados, item)
	}

	return respostaSucesso(requisicao.ID, "reservas do passageiro consultadas", resultados)
}

func tratarCancelarReserva(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	passageiroID string,
) protocol.Resposta {
	var dados protocol.CancelarReserva
	err := protocol.DecodificarEstrito(requisicao.Dados, &dados)
	if err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados do cancelamento inválidos")
	}

	reserva, existe := ctxSrv.catalogo.BuscarReservaPorID(dados.IDReserva)
	if !existe {
		return respostaErro(requisicao.ID, "cancelamento_recusado", "reserva não encontrada")
	}
	if reserva.PassageiroID != passageiroID {
		return respostaErro(requisicao.ID, "cancelamento_recusado", "reserva pertence a outro passageiro")
	}
	if !reserva.EstaConfirmada() {
		return respostaErro(requisicao.ID, "cancelamento_recusado", "a reserva não está confirmada")
	}

	if ctxSrv.consenso != nil && ctxSrv.cadeia != nil {
		if esc, temEscrow := ctxSrv.cadeia.ObterEscrow(dados.IDReserva); temEscrow && esc.Status == ledger.EscrowTravado {
			chaves, err := ctxSrv.usuarios.ObterChaves(passageiroID)
			if err != nil {
				return respostaErro(requisicao.ID, "cancelamento_recusado", err.Error())
			}
			if err := submeterCancelamentoLedger(context.Background(), ctxSrv, chaves, dados.IDReserva, "cancelamento pelo passageiro"); err != nil {
				return respostaErro(requisicao.ID, "cancelamento_recusado", err.Error())
			}
		}
	}

	err = ctxSrv.catalogo.CancelarReserva(dados.IDReserva, passageiroID)
	if err != nil {
		return respostaErro(requisicao.ID, "cancelamento_recusado", err.Error())
	}

	ctxSrv.coordenador.PropagarCancelamento(context.Background(), dados.IDReserva, reserva.Trechos())

	return respostaSucesso(requisicao.ID, "reserva cancelada com sucesso", nil)
}

func submeterCancelamentoLedger(
	ctx context.Context,
	ctxSrv *contextoServidor,
	chaves ledger.ParChaves,
	reservaID string,
	motivo string,
) error {
	payloadBytes, err := json.Marshal(ledger.PayloadCancelamento{
		ReservaID: reservaID,
		Motivo:    motivo,
	})
	if err != nil {
		return err
	}

	tx := ledger.Transacao{
		ID:        novoIDUnico("canc-" + reservaID),
		Tipo:      ledger.TipoCancelamento,
		Origem:    chaves.ChavePublica,
		Nonce:     ctxSrv.cadeia.ObterNonce(chaves.ChavePublica) + 1,
		Timestamp: time.Now().Unix(),
		Payload:   payloadBytes,
	}
	if err := ledger.AssinarTransacao(&tx, chaves.ChavePrivada); err != nil {
		return err
	}

	_, err = ctxSrv.consenso.SubmeterTransacoes(ctx, []ledger.Transacao{tx})
	return err
}

func tratarDepositarTokens(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	usuarioID string,
) protocol.Resposta {
	if ctxSrv.consenso == nil || ctxSrv.cadeia == nil {
		return respostaErro(requisicao.ID, "ledger_indisponivel", "ledger não inicializado neste servidor")
	}

	var dados protocol.DepositarTokens
	if err := protocol.DecodificarEstrito(requisicao.Dados, &dados); err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados de depósito inválidos")
	}
	if dados.Valor <= 0 {
		return respostaErro(requisicao.ID, "valor_invalido", "o valor do depósito deve ser positivo")
	}

	chaves, err := ctxSrv.usuarios.ObterChaves(usuarioID)
	if err != nil {
		return respostaErro(requisicao.ID, "usuario_invalido", err.Error())
	}

	motivo := strings.TrimSpace(dados.Motivo)
	if motivo == "" {
		motivo = "deposito"
	}

	payloadBytes, err := json.Marshal(ledger.PayloadCredito{
		Destino: chaves.ChavePublica,
		Valor:   dados.Valor,
		Motivo:  motivo,
	})
	if err != nil {
		return respostaErro(requisicao.ID, "erro_interno", "falha ao preparar depósito")
	}

	tx := ledger.Transacao{
		ID:        novoIDUnico("cred-" + usuarioID),
		Tipo:      ledger.TipoCredito,
		Origem:    chaves.ChavePublica,
		Nonce:     ctxSrv.cadeia.ObterNonce(chaves.ChavePublica) + 1,
		Timestamp: time.Now().Unix(),
		Payload:   payloadBytes,
	}
	if err := ledger.AssinarTransacao(&tx, chaves.ChavePrivada); err != nil {
		return respostaErro(requisicao.ID, "erro_assinatura", err.Error())
	}

	if _, err := ctxSrv.consenso.SubmeterTransacoes(context.Background(), []ledger.Transacao{tx}); err != nil {
		return respostaErro(requisicao.ID, "deposito_recusado", err.Error())
	}

	return respostaSucesso(requisicao.ID, "depósito em reais creditado na carteira com sucesso", protocol.CarteiraUsuario{
		UsuarioID:    usuarioID,
		ChavePublica: chaves.ChavePublica,
		Saldo:        ctxSrv.cadeia.ObterSaldo(chaves.ChavePublica),
		NonceAtual:   ctxSrv.cadeia.ObterNonce(chaves.ChavePublica),
	})
}

func tratarSacarTokens(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	usuarioID string,
) protocol.Resposta {
	if ctxSrv.consenso == nil || ctxSrv.cadeia == nil {
		return respostaErro(requisicao.ID, "ledger_indisponivel", "ledger não inicializado neste servidor")
	}

	var dados protocol.SacarTokens
	if err := protocol.DecodificarEstrito(requisicao.Dados, &dados); err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados de saque inválidos")
	}
	if dados.Valor <= 0 {
		return respostaErro(requisicao.ID, "valor_invalido", "o valor do saque deve ser positivo")
	}

	chaves, err := ctxSrv.usuarios.ObterChaves(usuarioID)
	if err != nil {
		return respostaErro(requisicao.ID, "usuario_invalido", err.Error())
	}

	motivo := strings.TrimSpace(dados.Motivo)
	if motivo == "" {
		motivo = "saque"
	}

	payloadBytes, err := json.Marshal(ledger.PayloadSaque{
		Origem: chaves.ChavePublica,
		Valor:  dados.Valor,
		Motivo: motivo,
	})
	if err != nil {
		return respostaErro(requisicao.ID, "erro_interno", "falha ao preparar saque")
	}

	tx := ledger.Transacao{
		ID:        novoIDUnico("saq-" + usuarioID),
		Tipo:      ledger.TipoSaque,
		Origem:    chaves.ChavePublica,
		Nonce:     ctxSrv.cadeia.ObterNonce(chaves.ChavePublica) + 1,
		Timestamp: time.Now().Unix(),
		Payload:   payloadBytes,
	}
	if err := ledger.AssinarTransacao(&tx, chaves.ChavePrivada); err != nil {
		return respostaErro(requisicao.ID, "erro_assinatura", err.Error())
	}

	if _, err := ctxSrv.consenso.SubmeterTransacoes(context.Background(), []ledger.Transacao{tx}); err != nil {
		return respostaErro(requisicao.ID, "saque_recusado", err.Error())
	}

	return respostaSucesso(requisicao.ID, "saque em reais realizado com sucesso", protocol.CarteiraUsuario{
		UsuarioID:    usuarioID,
		ChavePublica: chaves.ChavePublica,
		Saldo:        ctxSrv.cadeia.ObterSaldo(chaves.ChavePublica),
		NonceAtual:   ctxSrv.cadeia.ObterNonce(chaves.ChavePublica),
	})
}

func tratarConsultarCarteira(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	usuarioID string,
) protocol.Resposta {
	if ctxSrv.cadeia == nil {
		return respostaErro(requisicao.ID, "ledger_indisponivel", "ledger não inicializado neste servidor")
	}

	if ctxSrv.consenso != nil {
		_, _, _ = ctxSrv.consenso.SincronizarComRede(context.Background())
	}

	chaves, err := ctxSrv.usuarios.ObterChaves(usuarioID)
	if err != nil {
		return respostaErro(requisicao.ID, "usuario_invalido", err.Error())
	}

	return respostaSucesso(requisicao.ID, "carteira consultada com sucesso", protocol.CarteiraUsuario{
		UsuarioID:    usuarioID,
		ChavePublica: chaves.ChavePublica,
		Saldo:        ctxSrv.cadeia.ObterSaldo(chaves.ChavePublica),
		NonceAtual:   ctxSrv.cadeia.ObterNonce(chaves.ChavePublica),
	})
}

func tratarConcluirViagem(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	passageiroID string,
) protocol.Resposta {
	if ctxSrv.consenso == nil || ctxSrv.cadeia == nil {
		return respostaErro(requisicao.ID, "ledger_indisponivel", "ledger não inicializado neste servidor")
	}

	var dados protocol.ConcluirViagem
	if err := protocol.DecodificarEstrito(requisicao.Dados, &dados); err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados da conclusão inválidos")
	}

	reserva, existe := ctxSrv.catalogo.BuscarReservaPorID(dados.IDReserva)
	if !existe {
		return respostaErro(requisicao.ID, "reserva_nao_encontrada", "reserva não encontrada")
	}
	if reserva.PassageiroID != passageiroID {
		return respostaErro(requisicao.ID, "operacao_nao_autorizada", "apenas o passageiro titular pode confirmar a conclusão da viagem")
	}
	if !reserva.EstaConfirmada() {
		return respostaErro(requisicao.ID, "reserva_invalida", "apenas reservas confirmadas podem ser concluídas")
	}

	chaves, err := ctxSrv.usuarios.ObterChaves(passageiroID)
	if err != nil {
		return respostaErro(requisicao.ID, "usuario_invalido", err.Error())
	}

	payloadBytes, err := json.Marshal(ledger.PayloadEscrowRelease{
		ReservaID: dados.IDReserva,
	})
	if err != nil {
		return respostaErro(requisicao.ID, "erro_interno", "falha ao preparar liberação de pagamento")
	}

	tx := ledger.Transacao{
		ID:        novoIDUnico("rel-" + dados.IDReserva),
		Tipo:      ledger.TipoEscrowRelease,
		Origem:    chaves.ChavePublica,
		Nonce:     ctxSrv.cadeia.ObterNonce(chaves.ChavePublica) + 1,
		Timestamp: time.Now().Unix(),
		Payload:   payloadBytes,
	}
	if err := ledger.AssinarTransacao(&tx, chaves.ChavePrivada); err != nil {
		return respostaErro(requisicao.ID, "erro_assinatura", err.Error())
	}

	if _, err := ctxSrv.consenso.SubmeterTransacoes(context.Background(), []ledger.Transacao{tx}); err != nil {
		return respostaErro(requisicao.ID, "conclusao_recusada", err.Error())
	}

	return respostaSucesso(requisicao.ID, "viagem concluída e pagamento liberado aos motoristas", nil)
}

func tratarRegistrarReputacao(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	autorID string,
) protocol.Resposta {
	if ctxSrv.consenso == nil || ctxSrv.cadeia == nil {
		return respostaErro(requisicao.ID, "ledger_indisponivel", "ledger não inicializado neste servidor")
	}

	var dados protocol.RegistrarReputacao
	if err := protocol.DecodificarEstrito(requisicao.Dados, &dados); err != nil {
		return respostaErro(requisicao.ID, "dados_invalidos", "dados de reputação inválidos")
	}

	chavesAutor, err := ctxSrv.usuarios.ObterChaves(autorID)
	if err != nil {
		return respostaErro(requisicao.ID, "usuario_invalido", err.Error())
	}

	alvoPubKey := strings.TrimSpace(dados.AlvoPubKey)
	if alvoPubKey == "" && strings.TrimSpace(dados.AlvoUsuarioID) != "" {
		alvoPubKey, _ = ctxSrv.usuarios.ObterChavePublica(dados.AlvoUsuarioID)
	}
	if alvoPubKey == "" {
		if esc, existe := ctxSrv.cadeia.ObterEscrow(dados.IDReserva); existe {
			if chavesAutor.ChavePublica == esc.PassageiroPubKey && len(esc.Trechos) == 1 {
				alvoPubKey = esc.Trechos[0].MotoristaPubKey
			} else if chavesAutor.ChavePublica != esc.PassageiroPubKey {
				alvoPubKey = esc.PassageiroPubKey
			}
		}
	}
	if alvoPubKey == "" {
		return respostaErro(requisicao.ID, "alvo_nao_encontrado", "informe o ID ou chave pública do usuário avaliado")
	}

	tx, err := ledger.NovaTransacaoReputacao(
		novoIDUnico("rep-"+dados.IDReserva),
		chavesAutor,
		ctxSrv.cadeia.ObterNonce(chavesAutor.ChavePublica)+1,
		time.Now().Unix(),
		alvoPubKey,
		dados.IDReserva,
		dados.Categoria,
		dados.Nota,
		dados.Comentario,
	)
	if err != nil {
		return respostaErro(requisicao.ID, "reputacao_invalida", err.Error())
	}

	if err := ledger.ValidarAvaliacaoNaCadeia(ctxSrv.cadeia, tx); err != nil {
		return respostaErro(requisicao.ID, "reputacao_recusada", err.Error())
	}

	if _, err := ctxSrv.consenso.SubmeterTransacoes(context.Background(), []ledger.Transacao{tx}); err != nil {
		return respostaErro(requisicao.ID, "reputacao_recusada", err.Error())
	}

	return respostaSucesso(requisicao.ID, "ocorrência de reputação registrada na blockchain", nil)
}

func tratarConsultarReputacao(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	usuarioSessaoID string,
) protocol.Resposta {
	if ctxSrv.cadeia == nil {
		return respostaErro(requisicao.ID, "ledger_indisponivel", "ledger não inicializado neste servidor")
	}

	var dados protocol.ConsultarReputacao
	if len(requisicao.Dados) > 0 {
		if err := protocol.DecodificarEstrito(requisicao.Dados, &dados); err != nil {
			return respostaErro(requisicao.ID, "dados_invalidos", "parâmetros de consulta inválidos")
		}
	}

	if ctxSrv.consenso != nil {
		_, _, _ = ctxSrv.consenso.SincronizarComRede(context.Background())
	}

	alvoID := strings.TrimSpace(dados.UsuarioID)
	pubKey := strings.TrimSpace(dados.ChavePublica)
	if pubKey == "" {
		if alvoID == "" {
			alvoID = usuarioSessaoID
		}
		pubKey, _ = ctxSrv.usuarios.ObterChavePublica(alvoID)
	}
	if pubKey == "" {
		return respostaErro(requisicao.ID, "usuario_nao_encontrado", "chave pública do usuário não encontrada")
	}

	resumo, err := ledger.ConsultarReputacao(ctxSrv.cadeia, pubKey)
	if err != nil {
		return respostaErro(requisicao.ID, "erro_consulta", err.Error())
	}

	if alvoID == "" {
		if idLocal, ok := ctxSrv.usuarios.ObterIDPorChavePublica(pubKey); ok {
			alvoID = idLocal
		}
	}

	return respostaSucesso(requisicao.ID, "reputação consultada com sucesso", protocol.ResumoReputacao{
		UsuarioID:                 alvoID,
		ChavePublica:              resumo.UsuarioPubKey,
		TotalAvaliacoes:           resumo.TotalAvaliacoes,
		MediaNotas:                resumo.MediaNotas,
		TotalAusencias:            resumo.TotalAusencias,
		TotalCancelamentosTardios: resumo.TotalCancelamentosTardios,
		TotalDenuncias:            resumo.TotalDenuncias,
		Registros:                 converterOcorrenciasProtocolo(resumo.Registros),
	})
}

func tratarAuditarLedger(
	requisicao protocol.Requisicao,
	ctxSrv *contextoServidor,
	usuarioSessaoID string,
) protocol.Resposta {
	if ctxSrv.cadeia == nil || ctxSrv.consenso == nil {
		return respostaErro(requisicao.ID, "ledger_indisponivel", "ledger não inicializado neste servidor")
	}

	var dados protocol.AuditarLedger
	if len(requisicao.Dados) > 0 {
		if err := protocol.DecodificarEstrito(requisicao.Dados, &dados); err != nil {
			return respostaErro(requisicao.ID, "dados_invalidos", "parâmetros de auditoria inválidos")
		}
	}

	_, _, _ = ctxSrv.consenso.SincronizarComRede(context.Background())
	status := ctxSrv.consenso.StatusLocal()
	ativos, necessario, temQuorum := ctxSrv.consenso.TemQuorumEscrita(context.Background())

	relatorio := protocol.RelatorioAuditoria{
		EmpresaID:          status.EmpresaID,
		Altura:             status.Altura,
		UltimoHash:         status.UltimoHash,
		TotalTransacoes:    status.TotalTransacoes,
		CadeiaIntegra:      status.Integra,
		QuorumAtivo:        ativos,
		QuorumNecessario:   necessario,
		ModoSomenteLeitura: !temQuorum,
	}

	reservaID := strings.TrimSpace(dados.ReservaID)
	if reservaID != "" {
		if esc, existe := ctxSrv.cadeia.ObterEscrow(reservaID); existe {
			relatorio.EscrowStatus = string(esc.Status)
			relatorio.EscrowValorTotal = esc.ValorTotal
			relatorio.EscrowPassageiro = esc.PassageiroPubKey
		}
		if regs, err := ledger.ConsultarReputacaoPorReserva(ctxSrv.cadeia, reservaID); err == nil {
			relatorio.Ocorrencias = converterOcorrenciasProtocolo(regs)
		}
	}

	pubKey := strings.TrimSpace(dados.ChavePublica)
	if pubKey == "" && strings.TrimSpace(dados.UsuarioID) != "" {
		pubKey, _ = ctxSrv.usuarios.ObterChavePublica(dados.UsuarioID)
	}
	if pubKey == "" && reservaID == "" {
		pubKey, _ = ctxSrv.usuarios.ObterChavePublica(usuarioSessaoID)
	}
	if pubKey != "" {
		relatorio.SaldoUsuario = ctxSrv.cadeia.ObterSaldo(pubKey)
		if reservaID == "" {
			if rep, err := ledger.ConsultarReputacao(ctxSrv.cadeia, pubKey); err == nil {
				relatorio.Ocorrencias = converterOcorrenciasProtocolo(rep.Registros)
			}
		}
	}

	return respostaSucesso(requisicao.ID, "auditoria concluída", relatorio)
}

func converterOcorrenciasProtocolo(registros []ledger.RegistroReputacao) []protocol.OcorrenciaReputacao {
	out := make([]protocol.OcorrenciaReputacao, 0, len(registros))
	for _, r := range registros {
		out = append(out, protocol.OcorrenciaReputacao{
			TransacaoID:        r.TransacaoID,
			BlocoIndex:         r.BlocoIndex,
			EmpresaPropositora: r.EmpresaPropositora,
			Categoria:          r.Categoria,
			AutorPubKey:        r.AutorPubKey,
			AlvoPubKey:         r.AlvoPubKey,
			ReservaID:          r.ReservaID,
			Nota:               r.Nota,
			Comentario:         r.Comentario,
			Timestamp:          r.Timestamp,
		})
	}
	return out
}

func novoIDUnico(prefixo string) string {
	buf := make([]byte, 6)
	if _, err := rand.Read(buf); err == nil {
		return fmt.Sprintf("%s-%s", prefixo, hex.EncodeToString(buf))
	}
	return fmt.Sprintf("%s-%d", prefixo, time.Now().UnixNano())
}

func enviarResposta(conexao net.Conn, resposta protocol.Resposta) bool {
	bytesResposta, err := json.Marshal(resposta)
	if err != nil {
		return false
	}

	bytesResposta = append(bytesResposta, '\n')
	err = conexao.SetWriteDeadline(time.Now().Add(tempoMaximoEscrita))
	if err != nil {
		return false
	}

	_, err = conexao.Write(bytesResposta)
	return err == nil
}

func respostaSucesso(id string, mensagem string, dados any) protocol.Resposta {
	var rawDados []byte
	var err error

	if dados != nil {
		rawDados, err = json.Marshal(dados)
		if err != nil {
			return respostaErro(id, "erro_interno", "não foi possível serializar a resposta")
		}
	}

	return protocol.Resposta{
		Versao:   protocol.VersaoAtual,
		ID:       id,
		Sucesso:  true,
		Codigo:   "ok",
		Mensagem: mensagem,
		Dados:    rawDados,
	}
}

func respostaErro(id string, codigo string, mensagem string) protocol.Resposta {
	return protocol.Resposta{
		Versao:   protocol.VersaoAtual,
		ID:       id,
		Sucesso:  false,
		Codigo:   codigo,
		Mensagem: mensagem,
	}
}
