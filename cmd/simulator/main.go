package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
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

// MetricasSimulacao consolida os resultados de concorrencia (2PC) e da blockchain (escrow e consenso).
type MetricasSimulacao struct {
	TotalRequisicoes       int64
	Sucessos               int64
	FalhasOuAbortos        int64
	BlocosConfirmados      int64
	TokensMotoristaA       int64
	TokensMotoristaB       int64
	CadeiasConsistentes    bool
	ConservacaoTokensExata bool
	TempoTotal             time.Duration
}

func main() {
	numPassageiros := flag.Int("passageiros", 30, "Número de passageiros concorrentes")
	ipsFlag := flag.String("ips", "", "IPs ou endereços dos 3 servidores (A,B,C) separados por vírgula (ex.: 172.16.201.14,172.16.201.16,172.16.201.13)")
	restFlag := flag.String("rest", "", "URLs REST opcionais dos 3 servidores separadas por vírgula (padrão: http://<ip>:3090)")
	flag.Parse()

	brutoIPs := strings.TrimSpace(*ipsFlag)
	if brutoIPs == "" {
		brutoIPs = strings.TrimSpace(os.Getenv("VAIJUNTO_SIM_IPS"))
	}

	var metricas MetricasSimulacao
	modo := "Emulação Local (em memória)"
	if brutoIPs != "" {
		enderecosTCP, urlsREST, err := normalizarEnderecosRemotos(brutoIPs, *restFlag)
		if err != nil {
			log.Fatalf("Configuração inválida de IPs remotos: %v", err)
		}
		modo = fmt.Sprintf("Remoto (3 servidores reais: %s)", strings.Join(enderecosTCP, ", "))
		log.Printf("Iniciando Simulador no %s (%d passageiros simultâneos)...", modo, *numPassageiros)
		metricas, err = ExecutarCenarioCargaRemoto(*numPassageiros, enderecosTCP, urlsREST)
		if err != nil {
			log.Fatalf("Erro ao executar simulação remota: %v", err)
		}
	} else {
		log.Printf("Iniciando Simulador Autônomo com Blockchain (%d passageiros simultâneos)...", *numPassageiros)
		metricas = ExecutarCenarioCarga(*numPassageiros, nil)
	}

	fmt.Println("==================================================")
	fmt.Println("RELATÓRIO DO SIMULADOR DE CARGA E BLOCKCHAIN (Problema 3)")
	fmt.Println("==================================================")
	fmt.Printf("Modo de Execução: %s\n", modo)
	fmt.Printf("Passageiros Simultâneos: %d\n", *numPassageiros)
	fmt.Printf("Total de Reservas Tentadas: %d\n", metricas.TotalRequisicoes)
	fmt.Printf("Reservas Confirmadas (2PC + Escrow): %d\n", metricas.Sucessos)
	fmt.Printf("Reservas Abortadas / Sem Vagas: %d\n", metricas.FalhasOuAbortos)
	fmt.Printf("Altura Final da Blockchain: %d blocos\n", metricas.BlocosConfirmados)
	fmt.Printf("Repasse Motorista A (Empresa A): %d reais (R$ %d,00)\n",
		metricas.TokensMotoristaA, metricas.TokensMotoristaA)
	fmt.Printf("Repasse Motorista B (Empresa B): %d reais (R$ %d,00)\n",
		metricas.TokensMotoristaB, metricas.TokensMotoristaB)
	fmt.Printf("Conservação Exata de Reais: %v\n", metricas.ConservacaoTokensExata)
	fmt.Printf("Consistência das 3 Cadeias do Consórcio: %v\n", metricas.CadeiasConsistentes)
	fmt.Printf("Tempo de Execução: %v\n", metricas.TempoTotal)
	fmt.Println("==================================================")
}

// ExecutarCenarioCarga emula tres empresas independentes em memoria com 2PC, consenso e blockchain.
func ExecutarCenarioCarga(quantidadePassageiros int, falhaInjetadaFn func(empresaID string)) MetricasSimulacao {
	ctx := context.Background()

	// 1. Inicializa catalogos, gerenciadores de usuarios, cadeias e chaves das 3 empresas.
	catA := store.NovoCatalogoCaronas()
	catB := store.NovoCatalogoCaronas()
	catC := store.NovoCatalogoCaronas()

	usuariosA := auth.NovoGerenciadorUsuarios()
	usuariosB := auth.NovoGerenciadorUsuarios()
	usuariosC := auth.NovoGerenciadorUsuarios()

	_ = usuariosA.Registrar("motorista-a", "senha123", "motorista")
	_ = usuariosB.Registrar("motorista-b", "senha123", "motorista")
	pubMotoristaA, _ := usuariosA.ObterChavePublica("motorista-a")
	pubMotoristaB, _ := usuariosB.ObterChavePublica("motorista-b")

	cadeiaA, _ := ledger.NovaCadeia("")
	cadeiaB, _ := ledger.NovaCadeia("")
	cadeiaC, _ := ledger.NovaCadeia("")

	chavesEmpA, _ := ledger.GerarParChaves()
	chavesEmpB, _ := ledger.GerarParChaves()
	chavesEmpC, _ := ledger.GerarParChaves()

	chavesConsorcio := map[string]string{
		"empresa-a": chavesEmpA.ChavePublica,
		"empresa-b": chavesEmpB.ChavePublica,
		"empresa-c": chavesEmpC.ChavePublica,
	}

	inicioCaronaA := time.Now().Add(3 * time.Hour)
	caronaA, _ := domain.NovaCarona(
		"empresa-a",
		"carona-a1",
		"motorista-a",
		inicioCaronaA,
		[]string{"Cidade1", "Cidade2"},
		5,
		[]int64{1000},
		[]int{60},
	)
	_ = catA.Adicionar(caronaA)

	caronaB, _ := domain.NovaCarona(
		"empresa-b",
		"carona-b1",
		"motorista-b",
		inicioCaronaA.Add(2*time.Hour),
		[]string{"Cidade2", "Cidade3"},
		5,
		[]int64{1500},
		[]int{60},
	)
	_ = catB.Adicionar(caronaB)

	srvA := consorcio.NovoServidor("empresa-a", catA)
	srvB := consorcio.NovoServidor("empresa-b", catB)
	srvC := consorcio.NovoServidor("empresa-c", catC)

	roteador := &roundTripperRoteador{
		servidores: map[string]http.Handler{
			"http://empresa-a:3090": srvA.Handler(),
			"http://empresa-b:3090": srvB.Handler(),
			"http://empresa-c:3090": srvC.Handler(),
		},
	}
	clienteMapeado := &http.Client{Transport: roteador}

	parceirosDeA := map[string]config.Parceiro{
		"empresa-b": {ID: "empresa-b", URLBase: "http://empresa-b:3090"},
		"empresa-c": {ID: "empresa-c", URLBase: "http://empresa-c:3090"},
	}
	parceirosDeB := map[string]config.Parceiro{
		"empresa-a": {ID: "empresa-a", URLBase: "http://empresa-a:3090"},
		"empresa-c": {ID: "empresa-c", URLBase: "http://empresa-c:3090"},
	}
	parceirosDeC := map[string]config.Parceiro{
		"empresa-a": {ID: "empresa-a", URLBase: "http://empresa-a:3090"},
		"empresa-b": {ID: "empresa-b", URLBase: "http://empresa-b:3090"},
	}

	consensoA := consorcio.NovoMotorConsenso("empresa-a", chavesEmpA, cadeiaA, parceirosDeA, chavesConsorcio, clienteMapeado)
	consensoB := consorcio.NovoMotorConsenso("empresa-b", chavesEmpB, cadeiaB, parceirosDeB, chavesConsorcio, clienteMapeado)
	consensoC := consorcio.NovoMotorConsenso("empresa-c", chavesEmpC, cadeiaC, parceirosDeC, chavesConsorcio, clienteMapeado)

	srvA.ConfigurarLedger(consensoA, usuariosA)
	srvB.ConfigurarLedger(consensoB, usuariosB)
	srvC.ConfigurarLedger(consensoC, usuariosC)

	coordA := consorcio.NovoCoordenadorTransacao("empresa-a", catA, parceirosDeA, clienteMapeado)
	coordA.ConfigurarConsenso(consensoA)
	clienteConsorcioA := consorcio.NovoCliente(parceirosDeA, clienteMapeado)

	// 2. Registra os passageiros e credita 25 reais (valor de 1 itinerario completo) em lote no Bloco 1.
	const depositoInicial int64 = 25
	chavesPassageiros := make([]ledger.ParChaves, quantidadePassageiros)
	txsDeposito := make([]ledger.Transacao, 0, quantidadePassageiros)

	for i := 0; i < quantidadePassageiros; i++ {
		passID := fmt.Sprintf("passageiro-%d", i)
		_ = usuariosA.Registrar(passID, "senha123", "passageiro")
		chavesPass, _ := usuariosA.ObterChaves(passID)
		chavesPassageiros[i] = chavesPass

		payloadBytes, _ := json.Marshal(ledger.PayloadCredito{
			Destino: chavesPass.ChavePublica,
			Valor:   depositoInicial,
			Motivo:  "deposito",
		})
		tx := ledger.Transacao{
			ID:        fmt.Sprintf("dep-sim-%d", i),
			Tipo:      ledger.TipoCredito,
			Origem:    chavesEmpA.ChavePublica,
			Nonce:     uint64(i + 1),
			Timestamp: time.Now().Unix(),
			Payload:   payloadBytes,
		}
		_ = ledger.AssinarTransacao(&tx, chavesEmpA.ChavePrivada)
		txsDeposito = append(txsDeposito, tx)
	}

	if len(txsDeposito) > 0 {
		_, _ = consensoA.SubmeterTransacoes(ctx, txsDeposito)
	}

	// 3. Dispara a carga concorrente de passageiros disputando as 5 vagas com pagamento em escrow.
	var sucessos int64
	var falhas int64
	var wg sync.WaitGroup
	barreiraInicio := make(chan struct{})

	inicio := time.Now()

	for i := 0; i < quantidadePassageiros; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-barreiraInicio

			remotos, _ := clienteConsorcioA.BuscarTrechosEmTodasParceiras(ctx)
			todosTrechos := append(catA.ListarTrechos(), remotos...)

			itinerarios, err := search.BuscarItinerarios(todosTrechos, "Cidade1", "Cidade3", 1, time.Now())
			if err != nil || len(itinerarios) == 0 {
				atomic.AddInt64(&falhas, 1)
				return
			}

			if falhaInjetadaFn != nil && rand.Float32() < 0.2 {
				roteador.DesligarServidor("http://empresa-b:3090")
				falhaInjetadaFn("empresa-b")
			}

			refs := make([]domain.ReferenciaTrecho, 0, len(itinerarios[0].Trechos))
			for _, t := range itinerarios[0].Trechos {
				refs = append(refs, domain.ReferenciaTrecho{
					EmpresaID: t.EmpresaID,
					CaronaID:  t.CaronaID,
					Ordem:     t.Ordem,
				})
			}

			idReserva := fmt.Sprintf("reserva-sim-%d", id)
			passageiroID := fmt.Sprintf("passageiro-%d", id)
			chavesPass := chavesPassageiros[id]

			infoEscrow := &consorcio.InfoPagamentoEscrow{
				ChavesPassageiro: chavesPass,
				Nonce:            1,
				ValorTotal:       depositoInicial,
				Trechos: []ledger.TrechoEscrow{
					{MotoristaPubKey: pubMotoristaA, EmpresaID: "empresa-a", Valor: 10},
					{MotoristaPubKey: pubMotoristaB, EmpresaID: "empresa-b", Valor: 15},
				},
				InicioViagem: inicioCaronaA.Unix(),
			}

			_, err = coordA.ReservarItinerarioComEscrow(ctx, idReserva, passageiroID, 1, refs, infoEscrow)
			if err != nil {
				atomic.AddInt64(&falhas, 1)
				return
			}

			atomic.AddInt64(&sucessos, 1)

			// Conclui a viagem liberando o escrow para os dois motoristas e registra avaliacao on-chain.
			relBytes, _ := json.Marshal(ledger.PayloadEscrowRelease{ReservaID: idReserva})
			txRel := ledger.Transacao{
				ID:        "rel-" + idReserva,
				Tipo:      ledger.TipoEscrowRelease,
				Origem:    chavesPass.ChavePublica,
				Nonce:     2,
				Timestamp: inicioCaronaA.Add(4 * time.Hour).Unix(),
				Payload:   relBytes,
			}
			_ = ledger.AssinarTransacao(&txRel, chavesPass.ChavePrivada)

			txAval, errAval := ledger.NovaTransacaoReputacao(
				"aval-"+idReserva,
				chavesPass,
				3,
				inicioCaronaA.Add(4*time.Hour+time.Minute).Unix(),
				pubMotoristaA,
				idReserva,
				"AVALIACAO",
				5,
				"viagem simulada concluida",
			)
			if errAval == nil {
				_, _ = consensoA.SubmeterTransacoes(ctx, []ledger.Transacao{txRel, txAval})
			} else {
				_, _ = consensoA.SubmeterTransacoes(ctx, []ledger.Transacao{txRel})
			}
		}(i)
	}

	close(barreiraInicio)
	wg.Wait()
	duracao := time.Since(inicio)

	// Caso a Empresa B tenha sido desligada no teste de falha, religa e ressincroniza para verificar recuperacao.
	roteador.ReligarServidor("http://empresa-b:3090", srvB.Handler())
	_, _, _ = consensoB.SincronizarComRede(ctx)
	_, _, _ = consensoC.SincronizarComRede(ctx)

	// 4. Audita conservacao exata de tokens e convergencia de hash entre as 3 empresas.
	totalEmitido := int64(quantidadePassageiros) * depositoInicial
	var somaSaldos int64
	for _, ch := range chavesPassageiros {
		somaSaldos += cadeiaA.ObterSaldo(ch.ChavePublica)
	}
	saldoMotA := cadeiaA.ObterSaldo(pubMotoristaA)
	saldoMotB := cadeiaA.ObterSaldo(pubMotoristaB)
	somaSaldos += saldoMotA + saldoMotB

	for i := 0; i < quantidadePassageiros; i++ {
		if esc, existe := cadeiaA.ObterEscrow(fmt.Sprintf("reserva-sim-%d", i)); existe && esc.Status == ledger.EscrowTravado {
			somaSaldos += esc.ValorTotal
		}
	}

	hashA := cadeiaA.UltimoBloco().Hash
	hashB := cadeiaB.UltimoBloco().Hash
	hashC := cadeiaC.UltimoBloco().Hash
	consistentes := hashA == hashB && hashB == hashC &&
		len(cadeiaA.ObterBlocos()) == len(cadeiaB.ObterBlocos()) &&
		len(cadeiaB.ObterBlocos()) == len(cadeiaC.ObterBlocos())

	return MetricasSimulacao{
		TotalRequisicoes:       int64(quantidadePassageiros),
		Sucessos:               sucessos,
		FalhasOuAbortos:        falhas,
		BlocosConfirmados:      int64(len(cadeiaA.ObterBlocos())),
		TokensMotoristaA:       saldoMotA,
		TokensMotoristaB:       saldoMotB,
		CadeiasConsistentes:    consistentes,
		ConservacaoTokensExata: somaSaldos == totalEmitido,
		TempoTotal:             duracao,
	}
}

type roundTripperRoteador struct {
	mu         sync.RWMutex
	servidores map[string]http.Handler
}

func (r *roundTripperRoteador) DesligarServidor(urlBase string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.servidores, urlBase)
}

func (r *roundTripperRoteador) ReligarServidor(urlBase string, handler http.Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.servidores[urlBase] = handler
}

func (r *roundTripperRoteador) RoundTrip(req *http.Request) (*http.Response, error) {
	urlBase := fmt.Sprintf("%s://%s", req.URL.Scheme, req.URL.Host)
	r.mu.RLock()
	handler, existe := r.servidores[urlBase]
	r.mu.RUnlock()

	if !existe {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Body:       http.NoBody,
		}, nil
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder.Result(), nil
}

func normalizarEnderecosRemotos(brutoIPs, brutoREST string) ([]string, []string, error) {
	partes := strings.Split(brutoIPs, ",")
	enderecosTCP := make([]string, 0, len(partes))
	urlsREST := make([]string, 0, len(partes))

	for _, item := range partes {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		item = strings.TrimPrefix(item, "http://")
		item = strings.TrimPrefix(item, "https://")
		item = strings.TrimRight(item, "/")

		host := item
		tcpAddr := ""
		if strings.Contains(item, ":") {
			h, _, err := net.SplitHostPort(item)
			if err != nil {
				return nil, nil, fmt.Errorf("endereço inválido %q: %w", item, err)
			}
			host = h
			tcpAddr = item
		} else {
			tcpAddr = net.JoinHostPort(host, "3080")
		}

		enderecosTCP = append(enderecosTCP, tcpAddr)
		urlsREST = append(urlsREST, fmt.Sprintf("http://%s:3090", host))
	}

	if len(enderecosTCP) < 3 {
		return nil, nil, fmt.Errorf("informe os 3 servidores (Empresa A, B e C) separados por vírgula; recebido %d", len(enderecosTCP))
	}

	if strings.TrimSpace(brutoREST) != "" {
		partesREST := strings.Split(brutoREST, ",")
		customREST := make([]string, 0, len(partesREST))
		for _, u := range partesREST {
			u = strings.TrimRight(strings.TrimSpace(u), "/")
			if u == "" {
				continue
			}
			if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
				u = "http://" + u
			}
			customREST = append(customREST, u)
		}
		if len(customREST) != len(enderecosTCP) {
			return nil, nil, fmt.Errorf("a flag -rest deve informar a mesma quantidade de servidores (%d)", len(enderecosTCP))
		}
		urlsREST = customREST
	}

	return enderecosTCP, urlsREST, nil
}

type clienteSimTCP struct {
	conn     net.Conn
	encoder  *json.Encoder
	decoder  *json.Decoder
	contador uint64
}

func conectarSimTCP(endereco string) (*clienteSimTCP, error) {
	conn, err := net.DialTimeout("tcp", endereco, 10*time.Second)
	if err != nil {
		return nil, err
	}
	return &clienteSimTCP{
		conn:    conn,
		encoder: json.NewEncoder(conn),
		decoder: json.NewDecoder(conn),
	}, nil
}

func (c *clienteSimTCP) fechar() {
	if c != nil && c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *clienteSimTCP) enviar(operacao string, dados any, destino any) (protocol.Resposta, error) {
	dadosJSON, err := json.Marshal(dados)
	if err != nil {
		return protocol.Resposta{}, err
	}

	id := fmt.Sprintf("sim-req-%d", atomic.AddUint64(&c.contador, 1))
	req := protocol.Requisicao{
		Versao:   protocol.VersaoAtual,
		ID:       id,
		Operacao: operacao,
		Dados:    dadosJSON,
	}

	if err := c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return protocol.Resposta{}, err
	}
	if err := c.encoder.Encode(req); err != nil {
		return protocol.Resposta{}, err
	}
	if err := c.conn.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return protocol.Resposta{}, err
	}

	var resp protocol.Resposta
	if err := c.decoder.Decode(&resp); err != nil {
		return protocol.Resposta{}, err
	}
	if resp.Sucesso && destino != nil && len(resp.Dados) > 0 {
		if err := json.Unmarshal(resp.Dados, destino); err != nil {
			return protocol.Resposta{}, err
		}
	}
	return resp, nil
}

func (c *clienteSimTCP) registrarEAutenticar(usuarioID, senha, perfil string) error {
	resp, err := c.enviar("registrar_usuario", protocol.RegistrarUsuario{
		UsuarioID: usuarioID,
		Senha:     senha,
		Perfil:    perfil,
	}, nil)
	if err != nil {
		return err
	}
	if !resp.Sucesso {
		return fmt.Errorf("cadastro recusado (%s): %s", usuarioID, resp.Mensagem)
	}
	resp, err = c.enviar("iniciar_sessao", protocol.IniciarSessao{
		UsuarioID: usuarioID,
		Senha:     senha,
	}, nil)
	if err != nil {
		return err
	}
	if !resp.Sucesso {
		return fmt.Errorf("login recusado (%s): %s", usuarioID, resp.Mensagem)
	}
	return nil
}

// ExecutarCenarioCargaRemoto dispara carga concorrente TCP/REST contra os 3 servidores reais (ex.: em 3 PCs).
func ExecutarCenarioCargaRemoto(quantidadePassageiros int, enderecosTCP []string, urlsREST []string) (MetricasSimulacao, error) {
	if quantidadePassageiros <= 0 {
		return MetricasSimulacao{}, fmt.Errorf("quantidade de passageiros deve ser positiva")
	}
	if len(enderecosTCP) < 2 || len(urlsREST) < 3 {
		return MetricasSimulacao{}, fmt.Errorf("necessário configurar ao menos os 3 servidores do consórcio")
	}

	runID := fmt.Sprintf("%d", time.Now().UnixNano()%1000000)
	cidadeOrigem := "SimOrigem-" + runID
	cidadeMeio := "SimMeio-" + runID
	cidadeDestino := "SimDestino-" + runID
	motA := "sim-mot-a-" + runID
	motB := "sim-mot-b-" + runID

	// 1. Conecta nos nós A e B para cadastrar motoristas e publicar os trechos conectados de 5 vagas.
	cliMotA, err := conectarSimTCP(enderecosTCP[0])
	if err != nil {
		return MetricasSimulacao{}, fmt.Errorf("falha ao conectar na Empresa A (%s): %w", enderecosTCP[0], err)
	}
	defer cliMotA.fechar()

	cliMotB, err := conectarSimTCP(enderecosTCP[1])
	if err != nil {
		return MetricasSimulacao{}, fmt.Errorf("falha ao conectar na Empresa B (%s): %w", enderecosTCP[1], err)
	}
	defer cliMotB.fechar()

	if err := cliMotA.registrarEAutenticar(motA, "senha123", protocol.PerfilMotorista); err != nil {
		return MetricasSimulacao{}, err
	}
	if err := cliMotB.registrarEAutenticar(motB, "senha123", protocol.PerfilMotorista); err != nil {
		return MetricasSimulacao{}, err
	}

	inicioCaronaA := time.Now().Add(4 * time.Hour).UTC().Truncate(time.Second)
	resp, err := cliMotA.enviar("criar_carona", protocol.CriarCarona{
		ID:              "sim-car-a-" + runID,
		HorarioSaida:    inicioCaronaA.Format(time.RFC3339),
		Rota:            []string{cidadeOrigem, cidadeMeio},
		Capacidade:      5,
		PrecosCentavos:  []int64{1000},
		DuracoesMinutos: []int{60},
	}, nil)
	if err != nil || !resp.Sucesso {
		return MetricasSimulacao{}, fmt.Errorf("erro ao criar carona na Empresa A: err=%v resp=%+v", err, resp)
	}

	resp, err = cliMotB.enviar("criar_carona", protocol.CriarCarona{
		ID:              "sim-car-b-" + runID,
		HorarioSaida:    inicioCaronaA.Add(2 * time.Hour).Format(time.RFC3339),
		Rota:            []string{cidadeMeio, cidadeDestino},
		Capacidade:      5,
		PrecosCentavos:  []int64{1500},
		DuracoesMinutos: []int{60},
	}, nil)
	if err != nil || !resp.Sucesso {
		return MetricasSimulacao{}, fmt.Errorf("erro ao criar carona na Empresa B: err=%v resp=%+v", err, resp)
	}

	// 2. Abre conexões TCP para os passageiros e deposita 25 reais em cada carteira.
	const depositoInicial int64 = 25
	clientesPass := make([]*clienteSimTCP, quantidadePassageiros)
	for i := 0; i < quantidadePassageiros; i++ {
		cliPass, err := conectarSimTCP(enderecosTCP[0])
		if err != nil {
			return MetricasSimulacao{}, fmt.Errorf("falha ao conectar passageiro %d na Empresa A (%s): %w", i, enderecosTCP[0], err)
		}
		clientesPass[i] = cliPass
		defer cliPass.fechar()

		passID := fmt.Sprintf("sim-pass-%s-%d", runID, i)
		if err := cliPass.registrarEAutenticar(passID, "senha123", protocol.PerfilPassageiro); err != nil {
			return MetricasSimulacao{}, err
		}
		respDep, err := cliPass.enviar("depositar_tokens", protocol.DepositarTokens{
			Valor:  depositoInicial,
			Motivo: "deposito-simulador",
		}, nil)
		if err != nil || !respDep.Sucesso {
			return MetricasSimulacao{}, fmt.Errorf("falha ao depositar 25 reais para %s: err=%v resp=%+v", passID, err, respDep)
		}
	}

	// 3. Dispara os passageiros simultaneamente disputando as 5 vagas via TCP + 2PC + Blockchain.
	var sucessos int64
	var falhas int64
	var wg sync.WaitGroup
	barreiraInicio := make(chan struct{})
	dataBusca := inicioCaronaA.Add(-time.Hour).Format(time.RFC3339)

	inicio := time.Now()
	for i := 0; i < quantidadePassageiros; i++ {
		wg.Add(1)
		go func(id int, cli *clienteSimTCP) {
			defer wg.Done()
			<-barreiraInicio

			var itinerarios []protocol.ItinerarioEncontrado
			respBusca, err := cli.enviar("buscar_itinerarios", protocol.BuscarItinerarios{
				Origem:             cidadeOrigem,
				Destino:            cidadeDestino,
				QuantidadeAssentos: 1,
				DataDesejada:       dataBusca,
			}, &itinerarios)
			if err != nil || !respBusca.Sucesso || len(itinerarios) == 0 {
				atomic.AddInt64(&falhas, 1)
				return
			}

			refs := make([]protocol.ReferenciaTrecho, 0, len(itinerarios[0].Trechos))
			for _, t := range itinerarios[0].Trechos {
				refs = append(refs, protocol.ReferenciaTrecho{
					EmpresaID: t.EmpresaID,
					CaronaID:  t.CaronaID,
					Ordem:     t.Ordem,
				})
			}

			idReserva := fmt.Sprintf("res-sim-%s-%d", runID, id)
			respRes, err := cli.enviar("confirmar_reserva", protocol.ConfirmarReserva{
				IDReserva:          idReserva,
				QuantidadeAssentos: 1,
				Trechos:            refs,
			}, nil)
			if err != nil || !respRes.Sucesso {
				atomic.AddInt64(&falhas, 1)
				return
			}

			atomic.AddInt64(&sucessos, 1)

			// Conclui a viagem (ESCROW_RELEASE) e registra avaliação na blockchain.
			_, _ = cli.enviar("concluir_viagem", protocol.ConcluirViagem{
				IDReserva: idReserva,
			}, nil)

			alvoPub := ""
			if len(itinerarios[0].Trechos) > 0 {
				alvoPub = itinerarios[0].Trechos[0].MotoristaPubKey
			}
			_, _ = cli.enviar("registrar_reputacao", protocol.RegistrarReputacao{
				IDReserva:     idReserva,
				AlvoUsuarioID: motA,
				AlvoPubKey:    alvoPub,
				Categoria:     ledger.CategoriaAvaliacao,
				Nota:          5,
				Comentario:    "viagem simulada no consorcio real",
			}, nil)
		}(i, clientesPass[i])
	}

	close(barreiraInicio)
	wg.Wait()
	duracao := time.Since(inicio)

	// 4. Consulta os saldos finais dos motoristas/passageiros e verifica consistência das 3 cadeias REST.
	var cartA, cartB protocol.CarteiraUsuario
	_, _ = cliMotA.enviar("consultar_carteira", struct{}{}, &cartA)
	_, _ = cliMotB.enviar("consultar_carteira", struct{}{}, &cartB)

	somaSaldos := cartA.Saldo + cartB.Saldo
	for _, cli := range clientesPass {
		var cartP protocol.CarteiraUsuario
		_, _ = cli.enviar("consultar_carteira", struct{}{}, &cartP)
		somaSaldos += cartP.Saldo
	}

	httpClient := &http.Client{Timeout: 3 * time.Second}
	var alturaBase int64
	var hashBase string
	consistentes := true

	for idx, baseURL := range urlsREST {
		respHTTP, err := httpClient.Get(baseURL + "/api/v1/ledger/status")
		if err != nil {
			consistentes = false
			continue
		}
		var st consorcio.StatusLedgerResponse
		errDec := json.NewDecoder(respHTTP.Body).Decode(&st)
		_ = respHTTP.Body.Close()
		if errDec != nil || respHTTP.StatusCode != http.StatusOK || !st.Integra {
			consistentes = false
			continue
		}
		if idx == 0 {
			alturaBase = st.Altura
			hashBase = st.UltimoHash
		} else if st.Altura != alturaBase || st.UltimoHash != hashBase {
			consistentes = false
		}
	}

	totalEmitido := int64(quantidadePassageiros) * depositoInicial
	return MetricasSimulacao{
		TotalRequisicoes:       int64(quantidadePassageiros),
		Sucessos:               sucessos,
		FalhasOuAbortos:        falhas,
		BlocosConfirmados:      alturaBase,
		TokensMotoristaA:       cartA.Saldo,
		TokensMotoristaB:       cartB.Saldo,
		CadeiasConsistentes:    consistentes,
		ConservacaoTokensExata: somaSaldos == totalEmitido,
		TempoTotal:             duracao,
	}, nil
}
