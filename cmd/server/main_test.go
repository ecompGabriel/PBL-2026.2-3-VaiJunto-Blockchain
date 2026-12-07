package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"vaijunto/internal/auth"
	"vaijunto/internal/config"
	"vaijunto/internal/consorcio"
	"vaijunto/internal/domain"
	"vaijunto/internal/ledger"
	"vaijunto/internal/protocol"
	"vaijunto/internal/store"
)

func novoContextoServidorTeste(catalogo *store.CatalogoCaronas, usuarios *auth.GerenciadorUsuarios) *contextoServidor {
	cfg := &config.Config{
		EmpresaID: "empresa-1",
		Parceiros: make(map[string]config.Parceiro),
	}
	coordenador := consorcio.NovoCoordenadorTransacao("empresa-1", catalogo, cfg.Parceiros, nil)
	return &contextoServidor{
		config:      cfg,
		catalogo:    catalogo,
		usuarios:    usuarios,
		coordenador: coordenador,
	}
}

func TestTratarConexaoRejeitaJSONInvalidoSemCair(t *testing.T) {
	// net.Pipe cria duas pontas de net.Conn em memória. Ele permite testar o
	// protocolo sem abrir uma porta TCP real durante a suíte automatizada.
	servidor, cliente := net.Pipe()
	finalizou := make(chan struct{})

	go func() {
		tratarConexao(
			servidor,
			novoContextoServidorTeste(
				store.NovoCatalogoCaronas(),
				auth.NovoGerenciadorUsuarios(),
			),
		)
		close(finalizou)
	}()

	_, err := cliente.Write([]byte("{json inválido}\n"))
	if err != nil {
		t.Fatalf("não esperava erro ao enviar mensagem inválida: %v", err)
	}

	var resposta protocol.Resposta
	err = json.NewDecoder(cliente).Decode(&resposta)
	if err != nil {
		t.Fatalf("não esperava erro ao ler resposta: %v", err)
	}

	if resposta.Sucesso || resposta.Codigo != "mensagem_invalida" {
		t.Errorf(
			"resposta = sucesso %v, código %s; esperava mensagem_invalida",
			resposta.Sucesso,
			resposta.Codigo,
		)
	}

	cliente.Close()
	aguardarFimDaConexao(t, finalizou)
}

func TestTratarConexaoSuportaDesconexaoDuranteMensagem(t *testing.T) {
	// Simula um cliente que cai no meio de um JSON. O servidor deve encerrar só
	// esta goroutine, sem travar nem corromper seu estado compartilhado.
	servidor, cliente := net.Pipe()
	finalizou := make(chan struct{})

	go func() {
		tratarConexao(
			servidor,
			novoContextoServidorTeste(
				store.NovoCatalogoCaronas(),
				auth.NovoGerenciadorUsuarios(),
			),
		)
		close(finalizou)
	}()

	_, err := cliente.Write([]byte(`{"versao":"1.0","id":"req-1"`))
	if err != nil {
		t.Fatalf("não esperava erro ao enviar mensagem parcial: %v", err)
	}

	cliente.Close()
	aguardarFimDaConexao(t, finalizou)
}

func TestVariosClientesTCPNaoCausamOverbooking(t *testing.T) {
	// Cenário de carga: vinte passageiros disputarão, no mesmo instante, as
	// cinco vagas de um único trecho já publicado no catálogo.
	catalogo := store.NovoCatalogoCaronas()
	usuarios := auth.NovoGerenciadorUsuarios()
	ctxSrv := novoContextoServidorTeste(catalogo, usuarios)

	carona, err := domain.NovaCarona(
		"empresa-1",
		"carona-carga",
		"motorista-carga",
		time.Now().Add(time.Hour),
		[]string{"Feira", "Salvador"},
		5,
		[]int64{2000},
		[]int{60},
	)
	if err != nil {
		t.Fatalf("não esperava erro ao criar carona: %v", err)
	}

	err = catalogo.Adicionar(carona)
	if err != nil {
		t.Fatalf("não esperava erro ao adicionar carona: %v", err)
	}

	const quantidadeClientes = 20
	prontos := make(chan struct{}, quantidadeClientes)
	inicio := make(chan struct{})
	resultados := make(chan resultadoCliente, quantidadeClientes)
	var grupo sync.WaitGroup

	for i := 0; i < quantidadeClientes; i++ {
		usuarioID := fmt.Sprintf("passageiro-tcp-%d", i)
		err = usuarios.Registrar(usuarioID, "senha123", protocol.PerfilPassageiro)
		if err != nil {
			t.Fatalf("não esperava erro ao registrar usuário: %v", err)
		}

		grupo.Add(1)
		go executarClienteConcorrente(i, usuarioID, ctxSrv, prontos, inicio, resultados, &grupo)
	}

	// Só libera a disputa depois que todos os clientes terminaram o login e
	// sinalizaram que estão prontos. Isso torna a concorrência reproduzível.
	for i := 0; i < quantidadeClientes; i++ {
		<-prontos
	}

	inicioMedicao := time.Now()
	close(inicio)
	grupo.Wait()
	duracao := time.Since(inicioMedicao)
	close(resultados)

	sucessos := 0
	for resultado := range resultados {
		if resultado.err != nil {
			t.Errorf("cliente falhou na comunicação: %v", resultado.err)
			continue
		}
		if resultado.sucesso {
			sucessos++
		}
	}

	// A capacidade é cinco: mais sucessos indicariam overbooking; menos poderiam
	// indicar perda indevida de vagas ou falha de sincronização.
	if sucessos != 5 {
		t.Errorf("reservas confirmadas = %d; esperava 5", sucessos)
	}

	trechos := carona.Trechos()
	if trechos[0].AssentosDisponiveis != 0 {
		t.Errorf("assentos disponíveis = %d; esperava 0", trechos[0].AssentosDisponiveis)
	}

	t.Logf(
		"carga TCP: %d clientes, %d sucessos, %d falhas, duração %s",
		quantidadeClientes,
		sucessos,
		quantidadeClientes-sucessos,
		duracao,
	)
}

type resultadoCliente struct {
	sucesso bool
	err     error
}

func executarClienteConcorrente(
	numero int,
	usuarioID string,
	ctxSrv *contextoServidor,
	prontos chan<- struct{},
	inicio <-chan struct{},
	resultados chan<- resultadoCliente,
	grupo *sync.WaitGroup,
) {
	defer grupo.Done()

	// Cada cliente ganha uma conexão e uma sessão próprias, mas todos apontam
	// para o mesmo catálogo, que é o estado concorrente sob teste.
	servidor, cliente := net.Pipe()
	finalizou := make(chan struct{})
	go func() {
		tratarConexao(servidor, ctxSrv)
		close(finalizou)
	}()

	encoder := json.NewEncoder(cliente)
	decoder := json.NewDecoder(cliente)

	login := protocol.IniciarSessao{UsuarioID: usuarioID, Senha: "senha123"}
	resposta, err := enviarRequisicaoTeste(encoder, decoder, fmt.Sprintf("login-%d", numero), "iniciar_sessao", login)
	prontos <- struct{}{}
	if err != nil || !resposta.Sucesso {
		if err == nil {
			err = fmt.Errorf("login recusado: %s", resposta.Mensagem)
		}
		resultados <- resultadoCliente{err: err}
		cliente.Close()
		<-finalizou
		return
	}

	<-inicio

	confirmacao := protocol.ConfirmarReserva{
		IDReserva:          fmt.Sprintf("reserva-tcp-%d", numero),
		QuantidadeAssentos: 1,
		Trechos: []protocol.ReferenciaTrecho{
			{CaronaID: "carona-carga", Ordem: 0},
		},
	}

	resposta, err = enviarRequisicaoTeste(
		encoder,
		decoder,
		fmt.Sprintf("reserva-%d", numero),
		"confirmar_reserva",
		confirmacao,
	)
	resultados <- resultadoCliente{sucesso: resposta.Sucesso, err: err}

	cliente.Close()
	<-finalizou
}

func enviarRequisicaoTeste(
	encoder *json.Encoder,
	decoder *json.Decoder,
	id string,
	operacao string,
	dados any,
) (protocol.Resposta, error) {
	dadosJSON, err := json.Marshal(dados)
	if err != nil {
		return protocol.Resposta{}, err
	}

	requisicao := protocol.Requisicao{
		Versao:   protocol.VersaoAtual,
		ID:       id,
		Operacao: operacao,
		Dados:    dadosJSON,
	}

	err = encoder.Encode(requisicao)
	if err != nil {
		return protocol.Resposta{}, err
	}

	var resposta protocol.Resposta
	err = decoder.Decode(&resposta)
	return resposta, err
}

func aguardarFimDaConexao(t *testing.T, finalizou <-chan struct{}) {
	t.Helper()

	select {
	case <-finalizou:
	case <-time.After(time.Second):
		t.Fatal("o tratador da conexão não terminou após a desconexão")
	}
}

type roundTripperServidoresTeste struct {
	handlers map[string]http.Handler
}

func (r *roundTripperServidoresTeste) RoundTrip(req *http.Request) (*http.Response, error) {
	base := fmt.Sprintf("%s://%s", req.URL.Scheme, req.URL.Host)
	h, ok := r.handlers[base]
	if !ok {
		return nil, fmt.Errorf("servidor %s não encontrado", base)
	}
	gravador := httptest.NewRecorder()
	h.ServeHTTP(gravador, req)
	return gravador.Result(), nil
}

func criarConsorcio3ServidoresTCP(t *testing.T) map[string]*contextoServidor {
	t.Helper()

	ids := []string{"empresa-a", "empresa-b", "empresa-c"}
	urls := map[string]string{
		"empresa-a": "http://empresa-a:3090",
		"empresa-b": "http://empresa-b:3090",
		"empresa-c": "http://empresa-c:3090",
	}

	roteador := &roundTripperServidoresTeste{handlers: make(map[string]http.Handler)}
	httpClient := &http.Client{Transport: roteador}

	chavesPublicas := make(map[string]string)
	chavesNo := make(map[string]ledger.ParChaves)
	for _, id := range ids {
		par, err := ledger.GerarParChaves()
		if err != nil {
			t.Fatalf("erro ao gerar chaves de %s: %v", id, err)
		}
		chavesNo[id] = par
		chavesPublicas[id] = par.ChavePublica
	}

	contextos := make(map[string]*contextoServidor, len(ids))
	for _, id := range ids {
		parceiros := make(map[string]config.Parceiro)
		for _, outro := range ids {
			if outro != id {
				parceiros[outro] = config.Parceiro{ID: outro, URLBase: urls[outro]}
			}
		}

		cfg := &config.Config{EmpresaID: id, Parceiros: parceiros}
		catalogo := store.NovoCatalogoCaronas()
		usuarios := auth.NovoGerenciadorUsuarios()
		cadeia, err := ledger.NovaCadeia("")
		if err != nil {
			t.Fatalf("erro ao criar cadeia de %s: %v", id, err)
		}

		srvREST := consorcio.NovoServidor(id, catalogo)
		motor := consorcio.NovoMotorConsenso(id, chavesNo[id], cadeia, parceiros, chavesPublicas, httpClient)
		srvREST.ConfigurarLedger(motor, usuarios)
		roteador.handlers[urls[id]] = srvREST.Handler()

		coord := consorcio.NovoCoordenadorTransacao(id, catalogo, parceiros, httpClient)
		coord.ConfigurarConsenso(motor)

		contextos[id] = &contextoServidor{
			config:      cfg,
			catalogo:    catalogo,
			usuarios:    usuarios,
			clienteHTTP: consorcio.NovoCliente(parceiros, httpClient),
			coordenador: coord,
			cadeia:      cadeia,
			consenso:    motor,
		}
	}

	return contextos
}

func conectarClienteTCPMock(t *testing.T, ctxSrv *contextoServidor) (net.Conn, *json.Encoder, *json.Decoder, chan struct{}) {
	t.Helper()

	srvConn, cliConn := net.Pipe()
	finalizou := make(chan struct{})
	go func() {
		tratarConexao(srvConn, ctxSrv)
		close(finalizou)
	}()

	return cliConn, json.NewEncoder(cliConn), json.NewDecoder(cliConn), finalizou
}

func TestFluxoCompletoTCPComBlockchainEscrowEReputacao(t *testing.T) {
	nos := criarConsorcio3ServidoresTCP(t)

	// Conecta motorista A na empresa-a, motorista B na empresa-b e passageiro na empresa-a.
	cliMotA, encMotA, decMotA, fimMotA := conectarClienteTCPMock(t, nos["empresa-a"])
	cliMotB, encMotB, decMotB, fimMotB := conectarClienteTCPMock(t, nos["empresa-b"])
	cliPass, encPass, decPass, fimPass := conectarClienteTCPMock(t, nos["empresa-a"])

	defer func() {
		cliMotA.Close()
		cliMotB.Close()
		cliPass.Close()
		aguardarFimDaConexao(t, fimMotA)
		aguardarFimDaConexao(t, fimMotB)
		aguardarFimDaConexao(t, fimPass)
	}()

	// 1. Registra motoristas e passageiro.
	resp, err := enviarRequisicaoTeste(encMotA, decMotA, "1", "registrar_usuario", protocol.RegistrarUsuario{
		UsuarioID: "mot-a", Senha: "1234", Perfil: protocol.PerfilMotorista,
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao registrar mot-a: err=%v resp=%+v", err, resp)
	}

	resp, err = enviarRequisicaoTeste(encMotB, decMotB, "2", "registrar_usuario", protocol.RegistrarUsuario{
		UsuarioID: "mot-b", Senha: "1234", Perfil: protocol.PerfilMotorista,
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao registrar mot-b: err=%v resp=%+v", err, resp)
	}

	resp, err = enviarRequisicaoTeste(encPass, decPass, "3", "registrar_usuario", protocol.RegistrarUsuario{
		UsuarioID: "pass-1", Senha: "1234", Perfil: protocol.PerfilPassageiro,
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao registrar pass-1: err=%v resp=%+v", err, resp)
	}

	// 2. Motoristas publicam trechos conectados em empresas diferentes.
	saida1 := time.Now().Add(4 * time.Hour).UTC().Truncate(time.Second)
	saida2 := saida1.Add(2 * time.Hour)

	resp, err = enviarRequisicaoTeste(encMotA, decMotA, "4", "criar_carona", protocol.CriarCarona{
		ID: "car-a", HorarioSaida: saida1.Format(time.RFC3339),
		Rota: []string{"Feira", "Alagoinhas"}, Capacidade: 3, PrecosCentavos: []int64{1500}, DuracoesMinutos: []int{60},
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao criar car-a: err=%v resp=%+v", err, resp)
	}

	resp, err = enviarRequisicaoTeste(encMotB, decMotB, "5", "criar_carona", protocol.CriarCarona{
		ID: "car-b", HorarioSaida: saida2.Format(time.RFC3339),
		Rota: []string{"Alagoinhas", "Salvador"}, Capacidade: 3, PrecosCentavos: []int64{2500}, DuracoesMinutos: []int{90},
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao criar car-b: err=%v resp=%+v", err, resp)
	}

	// 3. Passageiro busca itinerarios.
	resp, err = enviarRequisicaoTeste(encPass, decPass, "6", "buscar_itinerarios", protocol.BuscarItinerarios{
		Origem: "Feira", Destino: "Salvador", QuantidadeAssentos: 1, DataDesejada: saida1.Add(-time.Hour).Format(time.RFC3339),
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao buscar itinerarios: err=%v resp=%+v", err, resp)
	}
	var itinerarios []protocol.ItinerarioEncontrado
	if err := json.Unmarshal(resp.Dados, &itinerarios); err != nil || len(itinerarios) != 1 {
		t.Fatalf("esperava 1 itinerario, obtido err=%v len=%d", err, len(itinerarios))
	}

	refs := []protocol.ReferenciaTrecho{
		{EmpresaID: "empresa-a", CaronaID: "car-a", Ordem: 0},
		{EmpresaID: "empresa-b", CaronaID: "car-b", Ordem: 0},
	}

	// 4. Tenta reservar sem saldo -> blockchain aborta e devolve vagas no 2PC.
	resp, err = enviarRequisicaoTeste(encPass, decPass, "7", "confirmar_reserva", protocol.ConfirmarReserva{
		IDReserva: "res-tcp-1", QuantidadeAssentos: 1, Trechos: refs,
	})
	if err != nil || resp.Sucesso {
		t.Fatalf("reserva sem saldo deveria falhar: err=%v resp=%+v", err, resp)
	}

	// 5. Passageiro deposita 50 reais (R$ 50,00).
	resp, err = enviarRequisicaoTeste(encPass, decPass, "8", "depositar_tokens", protocol.DepositarTokens{
		Valor: 50, Motivo: "deposito inicial",
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao depositar reais: err=%v resp=%+v", err, resp)
	}

	// 6. Agora confirma a reserva -> trava 40 reais em escrow.
	resp, err = enviarRequisicaoTeste(encPass, decPass, "9", "confirmar_reserva", protocol.ConfirmarReserva{
		IDReserva: "res-tcp-1", QuantidadeAssentos: 1, Trechos: refs,
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("reserva com saldo deveria suceder: err=%v resp=%+v", err, resp)
	}

	// Avaliar antes de concluir a viagem deve ser recusado.
	resp, err = enviarRequisicaoTeste(encPass, decPass, "10", "registrar_reputacao", protocol.RegistrarReputacao{
		IDReserva:  "res-tcp-1",
		AlvoPubKey: itinerarios[0].Trechos[0].MotoristaPubKey,
		Categoria:  ledger.CategoriaAvaliacao,
		Nota:       5,
		Comentario: "ainda nao viajei",
	})
	if err != nil || resp.Sucesso {
		t.Fatalf("avaliacao antes da conclusao deveria ser recusada: err=%v resp=%+v", err, resp)
	}

	// 7. Passageiro confirma conclusao da viagem -> motoristas recebem 15 e 25 reais.
	resp, err = enviarRequisicaoTeste(encPass, decPass, "11", "concluir_viagem", protocol.ConcluirViagem{
		IDReserva: "res-tcp-1",
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao concluir viagem: err=%v resp=%+v", err, resp)
	}

	resp, err = enviarRequisicaoTeste(encMotA, decMotA, "12", "consultar_carteira", struct{}{})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao consultar carteira de mot-a: %v", err)
	}
	var cartA protocol.CarteiraUsuario
	_ = json.Unmarshal(resp.Dados, &cartA)
	if cartA.Saldo != 15 {
		t.Fatalf("saldo esperado de mot-a = 15 reais, obtido %d", cartA.Saldo)
	}

	// Motorista A saca 5 reais (saldo vai de 15 para 10) e depois falha ao tentar sacar 50 reais.
	resp, err = enviarRequisicaoTeste(encMotA, decMotA, "12b", "sacar_tokens", protocol.SacarTokens{
		Valor: 5, Motivo: "saque pix",
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao sacar 5 reais de mot-a: err=%v resp=%+v", err, resp)
	}
	_ = json.Unmarshal(resp.Dados, &cartA)
	if cartA.Saldo != 10 {
		t.Fatalf("saldo esperado de mot-a apos saque de 5 = 10 reais, obtido %d", cartA.Saldo)
	}

	resp, err = enviarRequisicaoTeste(encMotA, decMotA, "12c", "sacar_tokens", protocol.SacarTokens{
		Valor: 50, Motivo: "saque excessivo",
	})
	if err != nil || resp.Sucesso {
		t.Fatalf("saque acima do saldo deveria ser recusado: err=%v resp=%+v", err, resp)
	}

	resp, err = enviarRequisicaoTeste(encMotB, decMotB, "13", "consultar_carteira", struct{}{})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao consultar carteira de mot-b: %v", err)
	}
	var cartB protocol.CarteiraUsuario
	_ = json.Unmarshal(resp.Dados, &cartB)
	if cartB.Saldo != 25 {
		t.Fatalf("saldo esperado de mot-b = 25 reais, obtido %d", cartB.Saldo)
	}

	// 8. Passageiro avalia mot-b e verifica a reputacao consultada por empresa-a.
	resp, err = enviarRequisicaoTeste(encPass, decPass, "14", "registrar_reputacao", protocol.RegistrarReputacao{
		IDReserva:  "res-tcp-1",
		AlvoPubKey: cartB.ChavePublica,
		Categoria:  ledger.CategoriaAvaliacao,
		Nota:       5,
		Comentario: "viagem excelente",
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("avaliacao apos viagem deveria ser aceita: err=%v resp=%+v", err, resp)
	}

	resp, err = enviarRequisicaoTeste(encPass, decPass, "15", "consultar_reputacao", protocol.ConsultarReputacao{
		ChavePublica: cartB.ChavePublica,
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao consultar reputacao de mot-b: %v", err)
	}
	var rep protocol.ResumoReputacao
	_ = json.Unmarshal(resp.Dados, &rep)
	if rep.TotalAvaliacoes != 1 || rep.MediaNotas != 5.0 {
		t.Fatalf("reputacao inesperada para mot-b: %+v", rep)
	}

	// 9. Auditoria pela propria operacao auditar_ledger.
	resp, err = enviarRequisicaoTeste(encPass, decPass, "16", "auditar_ledger", protocol.AuditarLedger{
		ReservaID: "res-tcp-1",
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha na auditoria do ledger: err=%v resp=%+v", err, resp)
	}
	var rel protocol.RelatorioAuditoria
	_ = json.Unmarshal(resp.Dados, &rel)
	if !rel.CadeiaIntegra || rel.EscrowStatus != string(ledger.EscrowLiberado) || rel.EscrowValorTotal != 40 {
		t.Fatalf("relatorio de auditoria inesperado: %+v", rel)
	}
}

func TestCancelamentoTCPAplicaRegraNaBlockchain(t *testing.T) {
	nos := criarConsorcio3ServidoresTCP(t)

	cliMot, encMot, decMot, fimMot := conectarClienteTCPMock(t, nos["empresa-a"])
	cliPass, encPass, decPass, fimPass := conectarClienteTCPMock(t, nos["empresa-a"])
	defer func() {
		cliMot.Close()
		cliPass.Close()
		aguardarFimDaConexao(t, fimMot)
		aguardarFimDaConexao(t, fimPass)
	}()

	_, _ = enviarRequisicaoTeste(encMot, decMot, "1", "registrar_usuario", protocol.RegistrarUsuario{
		UsuarioID: "mot-canc", Senha: "1234", Perfil: protocol.PerfilMotorista,
	})
	_, _ = enviarRequisicaoTeste(encPass, decPass, "2", "registrar_usuario", protocol.RegistrarUsuario{
		UsuarioID: "pass-canc", Senha: "1234", Perfil: protocol.PerfilPassageiro,
	})

	// Carona saindo em 30 minutos (< 2h) -> cancelamento do passageiro deve reter 20%.
	saidaProxima := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Second)
	_, _ = enviarRequisicaoTeste(encMot, decMot, "3", "criar_carona", protocol.CriarCarona{
		ID: "car-prox", HorarioSaida: saidaProxima.Format(time.RFC3339),
		Rota: []string{"Feira", "Salvador"}, Capacidade: 2, PrecosCentavos: []int64{1000}, DuracoesMinutos: []int{60},
	})

	_, _ = enviarRequisicaoTeste(encPass, decPass, "4", "depositar_tokens", protocol.DepositarTokens{Valor: 10})
	resp, err := enviarRequisicaoTeste(encPass, decPass, "5", "confirmar_reserva", protocol.ConfirmarReserva{
		IDReserva: "res-tardia", QuantidadeAssentos: 1,
		Trechos: []protocol.ReferenciaTrecho{{EmpresaID: "empresa-a", CaronaID: "car-prox", Ordem: 0}},
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao confirmar reserva: err=%v resp=%+v", err, resp)
	}

	resp, err = enviarRequisicaoTeste(encPass, decPass, "6", "cancelar_reserva", protocol.CancelarReserva{
		IDReserva: "res-tardia",
	})
	if err != nil || !resp.Sucesso {
		t.Fatalf("falha ao cancelar reserva: err=%v resp=%+v", err, resp)
	}

	// Passageiro recebe 80% (8 reais) e motorista recebe 20% (2 reais) de compensacao.
	resp, _ = enviarRequisicaoTeste(encPass, decPass, "7", "consultar_carteira", struct{}{})
	var cartPass protocol.CarteiraUsuario
	_ = json.Unmarshal(resp.Dados, &cartPass)
	if cartPass.Saldo != 8 {
		t.Fatalf("esperado saldo 8 reais apos multa de 20%%, obtido %d", cartPass.Saldo)
	}

	resp, _ = enviarRequisicaoTeste(encMot, decMot, "8", "consultar_carteira", struct{}{})
	var cartMot protocol.CarteiraUsuario
	_ = json.Unmarshal(resp.Dados, &cartMot)
	if cartMot.Saldo != 2 {
		t.Fatalf("esperado saldo 2 reais para motorista por cancelamento tardio, obtido %d", cartMot.Saldo)
	}

	// Tambem contabiliza 1 cancelamento tardio na reputacao do passageiro.
	resp, _ = enviarRequisicaoTeste(encPass, decPass, "9", "consultar_reputacao", protocol.ConsultarReputacao{UsuarioID: "pass-canc"})
	var repPass protocol.ResumoReputacao
	_ = json.Unmarshal(resp.Dados, &repPass)
	if repPass.TotalCancelamentosTardios != 1 {
		t.Fatalf("esperado 1 cancelamento tardio na reputacao do passageiro, obtido %d", repPass.TotalCancelamentosTardios)
	}
	_ = context.Background()
}
