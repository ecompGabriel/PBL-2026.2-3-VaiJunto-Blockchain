package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"

	"vaijunto/internal/auth"
	"vaijunto/internal/config"
	"vaijunto/internal/consorcio"
	"vaijunto/internal/domain"
	"vaijunto/internal/ledger"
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
	flag.Parse()

	log.Printf("Iniciando Simulador Autônomo com Blockchain (%d passageiros simultâneos)...", *numPassageiros)

	metricas := ExecutarCenarioCarga(*numPassageiros, nil)

	fmt.Println("==================================================")
	fmt.Println("RELATÓRIO DO SIMULADOR DE CARGA E BLOCKCHAIN (Problema 3)")
	fmt.Println("==================================================")
	fmt.Printf("Passageiros Simultâneos: %d\n", *numPassageiros)
	fmt.Printf("Total de Reservas Tentadas: %d\n", metricas.TotalRequisicoes)
	fmt.Printf("Reservas Confirmadas (2PC + Escrow): %d\n", metricas.Sucessos)
	fmt.Printf("Reservas Abortadas / Sem Vagas: %d\n", metricas.FalhasOuAbortos)
	fmt.Printf("Altura Final da Blockchain: %d blocos\n", metricas.BlocosConfirmados)
	fmt.Printf("Repasse Motorista A (Empresa A): %d tokens (R$ %d,%02d)\n",
		metricas.TokensMotoristaA, metricas.TokensMotoristaA/100, metricas.TokensMotoristaA%100)
	fmt.Printf("Repasse Motorista B (Empresa B): %d tokens (R$ %d,%02d)\n",
		metricas.TokensMotoristaB, metricas.TokensMotoristaB/100, metricas.TokensMotoristaB%100)
	fmt.Printf("Conservação Exata de Tokens: %v\n", metricas.ConservacaoTokensExata)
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

	// 2. Registra os passageiros e credita 2500 tokens (valor de 1 itinerario completo) em lote no Bloco 1.
	const depositoInicial int64 = 2500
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
					{MotoristaPubKey: pubMotoristaA, EmpresaID: "empresa-a", Valor: 1000},
					{MotoristaPubKey: pubMotoristaB, EmpresaID: "empresa-b", Valor: 1500},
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
