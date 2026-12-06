package consorcio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"vaijunto/internal/config"
	"vaijunto/internal/domain"
	"vaijunto/internal/ledger"
	"vaijunto/internal/store"
)

type roteadorConsorcioMock struct {
	mu         sync.RWMutex
	handlers   map[string]http.Handler
	desligados map[string]bool
}

func novoRoteadorConsorcioMock() *roteadorConsorcioMock {
	return &roteadorConsorcioMock{
		handlers:   make(map[string]http.Handler),
		desligados: make(map[string]bool),
	}
}

func (r *roteadorConsorcioMock) Registrar(baseURL string, h http.Handler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[baseURL] = h
}

func (r *roteadorConsorcioMock) Desligar(baseURL string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.desligados[baseURL] = true
}

func (r *roteadorConsorcioMock) Ligar(baseURL string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.desligados[baseURL] = false
}

func (r *roteadorConsorcioMock) RoundTrip(req *http.Request) (*http.Response, error) {
	base := fmt.Sprintf("%s://%s", req.URL.Scheme, req.URL.Host)

	r.mu.RLock()
	desligado := r.desligados[base]
	handler, existe := r.handlers[base]
	r.mu.RUnlock()

	if desligado || !existe {
		return nil, fmt.Errorf("servidor %s indisponivel", base)
	}

	gravador := httptest.NewRecorder()
	handler.ServeHTTP(gravador, req)
	return gravador.Result(), nil
}

type noConsorcioTeste struct {
	id       string
	url      string
	chaves   ledger.ParChaves
	catalogo *store.CatalogoCaronas
	cadeia   *ledger.Cadeia
	servidor *ServidorConsorcio
	motor    *MotorConsenso
}

func criarRede3NosTeste(t *testing.T) (map[string]*noConsorcioTeste, *roteadorConsorcioMock) {
	t.Helper()

	roteador := novoRoteadorConsorcioMock()
	httpClient := &http.Client{Transport: roteador}

	ids := []string{"empresa-a", "empresa-b", "empresa-c"}
	urls := map[string]string{
		"empresa-a": "http://empresa-a:3090",
		"empresa-b": "http://empresa-b:3090",
		"empresa-c": "http://empresa-c:3090",
	}

	chavesPublicas := make(map[string]string)
	chavesPorNo := make(map[string]ledger.ParChaves)
	for _, id := range ids {
		par, err := ledger.GerarParChaves()
		if err != nil {
			t.Fatalf("erro ao gerar chaves de %s: %v", id, err)
		}
		chavesPorNo[id] = par
		chavesPublicas[id] = par.ChavePublica
	}

	nos := make(map[string]*noConsorcioTeste, len(ids))
	for _, id := range ids {
		parceiros := make(map[string]config.Parceiro)
		for _, outroID := range ids {
			if outroID != id {
				parceiros[outroID] = config.Parceiro{ID: outroID, URLBase: urls[outroID]}
			}
		}

		catalogo := store.NovoCatalogoCaronas()
		cadeia, err := ledger.NovaCadeia("")
		if err != nil {
			t.Fatalf("erro ao criar cadeia de %s: %v", id, err)
		}

		servidor := NovoServidor(id, catalogo)
		motor := NovoMotorConsenso(id, chavesPorNo[id], cadeia, parceiros, chavesPublicas, httpClient)
		servidor.ConfigurarLedger(motor, nil)
		roteador.Registrar(urls[id], servidor.Handler())

		nos[id] = &noConsorcioTeste{
			id:       id,
			url:      urls[id],
			chaves:   chavesPorNo[id],
			catalogo: catalogo,
			cadeia:   cadeia,
			servidor: servidor,
			motor:    motor,
		}
	}

	return nos, roteador
}

func assinarTxTeste(t *testing.T, id string, tipo ledger.TipoTransacao, chaves ledger.ParChaves, nonce uint64, timestamp int64, payload any) ledger.Transacao {
	t.Helper()

	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("erro ao serializar payload: %v", err)
	}
	tx := ledger.Transacao{
		ID:        id,
		Tipo:      tipo,
		Origem:    chaves.ChavePublica,
		Nonce:     nonce,
		Timestamp: timestamp,
		Payload:   raw,
	}
	if err := ledger.AssinarTransacao(&tx, chaves.ChavePrivada); err != nil {
		t.Fatalf("erro ao assinar transacao: %v", err)
	}
	return tx
}

func TestConsenso3ServidoresEQuorum2De3(t *testing.T) {
	nos, _ := criarRede3NosTeste(t)
	ctx := context.Background()

	motorA := nos["empresa-a"].motor
	if motorA.TotalNos() != 3 {
		t.Fatalf("esperado TotalNos=3, obtido %d", motorA.TotalNos())
	}
	if motorA.QuorumMinimo() != 2 {
		t.Fatalf("esperado QuorumMinimo=2, obtido %d", motorA.QuorumMinimo())
	}

	ativos, necessario, ok := motorA.TemQuorumEscrita(ctx)
	if !ok || ativos != 3 || necessario != 2 {
		t.Fatalf("quorum inesperado: ativos=%d necessario=%d ok=%v", ativos, necessario, ok)
	}

	passageiro, _ := ledger.GerarParChaves()
	txCred := assinarTxTeste(t, "tx-c1", ledger.TipoCredito, passageiro, 1, 1000, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   150,
		Motivo:  "deposito",
	})

	resultado, err := motorA.SubmeterTransacoes(ctx, []ledger.Transacao{txCred})
	if err != nil {
		t.Fatalf("nao esperava erro ao submeter bloco em consenso: %v", err)
	}
	if resultado.VotosFavoraveis != 3 {
		t.Fatalf("esperado 3 votos favoraveis, obtido %d", resultado.VotosFavoraveis)
	}

	for id, no := range nos {
		if len(no.cadeia.ObterBlocos()) != 2 {
			t.Fatalf("no %s deveria ter 2 blocos, tem %d", id, len(no.cadeia.ObterBlocos()))
		}
		if saldo := no.cadeia.ObterSaldo(passageiro.ChavePublica); saldo != 150 {
			t.Fatalf("saldo no no %s esperado 150, obtido %d", id, saldo)
		}
	}
}

func TestToleranciaAFalha1NoEModoSomenteLeituraCom1De3(t *testing.T) {
	nos, roteador := criarRede3NosTeste(t)
	ctx := context.Background()

	passageiro, _ := ledger.GerarParChaves()
	tx1 := assinarTxTeste(t, "tx-1", ledger.TipoCredito, passageiro, 1, 1000, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   100,
		Motivo:  "deposito",
	})
	if _, err := nos["empresa-a"].motor.SubmeterTransacoes(ctx, []ledger.Transacao{tx1}); err != nil {
		t.Fatalf("erro no bloco 1: %v", err)
	}

	// Derruba 1 servidor (empresa-c): com 2/3 ativos a rede ainda deve aprovar escrita.
	roteador.Desligar(nos["empresa-c"].url)

	ativos, necessario, ok := nos["empresa-a"].motor.TemQuorumEscrita(ctx)
	if !ok || ativos != 2 || necessario != 2 {
		t.Fatalf("com 1 servidor caido deveria manter quorum 2/2: ativos=%d ok=%v", ativos, ok)
	}

	tx2 := assinarTxTeste(t, "tx-2", ledger.TipoCredito, passageiro, 2, 1100, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   50,
		Motivo:  "deposito-extra",
	})
	if _, err := nos["empresa-a"].motor.SubmeterTransacoes(ctx, []ledger.Transacao{tx2}); err != nil {
		t.Fatalf("rede com 2/3 servidores deveria continuar aceitando escrita: %v", err)
	}
	if saldo := nos["empresa-b"].cadeia.ObterSaldo(passageiro.ChavePublica); saldo != 150 {
		t.Fatalf("empresa-b deveria ter saldo 150, obtido %d", saldo)
	}

	// Derruba o 2o servidor (empresa-b): sobra apenas 1/3 -> modo somente leitura!
	roteador.Desligar(nos["empresa-b"].url)

	ativos, _, ok = nos["empresa-a"].motor.TemQuorumEscrita(ctx)
	if ok || ativos != 1 {
		t.Fatalf("com apenas 1 servidor nao pode ter quorum: ativos=%d ok=%v", ativos, ok)
	}

	tx3 := assinarTxTeste(t, "tx-3", ledger.TipoCredito, passageiro, 3, 1200, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   25,
		Motivo:  "sem-quorum",
	})
	_, err := nos["empresa-a"].motor.SubmeterTransacoes(ctx, []ledger.Transacao{tx3})
	if !errors.Is(err, ErrQuorumInsuficiente) {
		t.Fatalf("esperava ErrQuorumInsuficiente em modo somente leitura, obtido: %v", err)
	}

	// Leitura local continua funcionando normalmente sem alterar o saldo anterior.
	if saldo := nos["empresa-a"].cadeia.ObterSaldo(passageiro.ChavePublica); saldo != 150 {
		t.Fatalf("leitura em modo somente leitura deveria manter saldo 150, obtido %d", saldo)
	}
}

func TestSincronizacaoPosQuedaMaiorVolume(t *testing.T) {
	nos, roteador := criarRede3NosTeste(t)
	ctx := context.Background()

	// Desliga empresa-c antes de gravar 2 novos blocos em A e B.
	roteador.Desligar(nos["empresa-c"].url)

	passageiro, _ := ledger.GerarParChaves()
	tx1 := assinarTxTeste(t, "tx-sync-1", ledger.TipoCredito, passageiro, 1, 1000, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   80,
		Motivo:  "deposito",
	})
	tx2 := assinarTxTeste(t, "tx-sync-2", ledger.TipoCredito, passageiro, 2, 1100, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   20,
		Motivo:  "deposito",
	})

	if _, err := nos["empresa-a"].motor.SubmeterTransacoes(ctx, []ledger.Transacao{tx1}); err != nil {
		t.Fatalf("erro no bloco 1: %v", err)
	}
	if _, err := nos["empresa-b"].motor.SubmeterTransacoes(ctx, []ledger.Transacao{tx2}); err != nil {
		t.Fatalf("erro no bloco 2: %v", err)
	}

	if len(nos["empresa-c"].cadeia.ObterBlocos()) != 1 {
		t.Fatalf("empresa-c deveria estar atrasada com 1 bloco")
	}

	// Religa empresa-c e executa ressincronizacao consultando a rede.
	roteador.Ligar(nos["empresa-c"].url)
	atualizada, origem, err := nos["empresa-c"].motor.SincronizarComRede(ctx)
	if err != nil {
		t.Fatalf("erro ao sincronizar empresa-c apos queda: %v", err)
	}
	if !atualizada || origem == "" {
		t.Fatalf("esperava atualizacao da cadeia de empresa-c, obtido atualizada=%v origem=%q", atualizada, origem)
	}
	if len(nos["empresa-c"].cadeia.ObterBlocos()) != 3 {
		t.Fatalf("esperado 3 blocos apos ressincronizacao, obtido %d", len(nos["empresa-c"].cadeia.ObterBlocos()))
	}
	if saldo := nos["empresa-c"].cadeia.ObterSaldo(passageiro.ChavePublica); saldo != 100 {
		t.Fatalf("esperado saldo 100 apos sincronizacao, obtido %d", saldo)
	}
}

func TestRejeicaoAutomaticaDeHistoricoAdulterado(t *testing.T) {
	nos, _ := criarRede3NosTeste(t)
	ctx := context.Background()

	passageiro, _ := ledger.GerarParChaves()
	tx1 := assinarTxTeste(t, "tx-honesta", ledger.TipoCredito, passageiro, 1, 1000, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   100,
		Motivo:  "deposito",
	})
	if _, err := nos["empresa-a"].motor.SubmeterTransacoes(ctx, []ledger.Transacao{tx1}); err != nil {
		t.Fatalf("erro ao gravar bloco honesto: %v", err)
	}

	// Simula adulteracao manual no historico interno da empresa-c (alterando o ID sem refazer validacao).
	nos["empresa-c"].cadeia.Blocos[1].Transacoes[0].ID = "tx-adulterada"

	if err := nos["empresa-c"].motor.VerificarIntegridadeLocal(); !errors.Is(err, ErrCadeiaLocalAdulterada) {
		t.Fatalf("esperava ErrCadeiaLocalAdulterada no no fraudado, obtido: %v", err)
	}

	// TemQuorumEscrita na empresa-a deve ignorar o no adulterado (contando apenas 2 nos integros: A e B).
	ativos, necessario, ok := nos["empresa-a"].motor.TemQuorumEscrita(ctx)
	if !ok || ativos != 2 || necessario != 2 {
		t.Fatalf("no adulterado nao pode contar como saudavel no quorum: ativos=%d ok=%v", ativos, ok)
	}

	// Empresa-c adulterada tentando submeter um novo bloco deve ser rejeitada pelo proprio motor e pelos pares.
	txFake := assinarTxTeste(t, "tx-fake", ledger.TipoCredito, passageiro, 2, 1200, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   999,
		Motivo:  "fraude",
	})
	if _, err := nos["empresa-c"].motor.SubmeterTransacoes(ctx, []ledger.Transacao{txFake}); err == nil {
		t.Fatal("esperava rejeicao quando no adulterado tenta propor bloco")
	}

	// Se a empresa-c recalcular o hash do bloco adulterado e tentar propor um bloco encadeado nele, A rejeita.
	nos["empresa-c"].cadeia.Blocos[1].Hash = nos["empresa-c"].cadeia.Blocos[1].CalcularHash()
	blocoFraudado := ledger.NovoBloco(nos["empresa-c"].cadeia.UltimoBloco(), []ledger.Transacao{txFake}, "empresa-c")
	blocoFraudado.Assinatura_Empresa, _ = ledger.AssinarDados(nos["empresa-c"].chaves.ChavePrivada, []byte(blocoFraudado.Hash))
	if err := nos["empresa-a"].motor.ReceberPropostaBloco(blocoFraudado); err == nil {
		t.Fatal("empresa-a deveria rejeitar proposta encadeada em bloco adulterado")
	}

	// Mesmo que empresa-c fabrique uma cadeia mais longa sem assinatura valida, empresa-a rejeita na sincronizacao.
	cadeiaForjada := append(nos["empresa-a"].cadeia.ObterBlocos(), ledger.NovoBloco(nos["empresa-a"].cadeia.UltimoBloco(), []ledger.Transacao{
		{ID: "tx-sem-assinatura", Tipo: ledger.TipoCredito, Origem: passageiro.ChavePublica, Nonce: 2, Timestamp: 1500},
	}, "empresa-c"))
	nos["empresa-c"].cadeia.Blocos = cadeiaForjada

	atualizada, _, err := nos["empresa-a"].motor.SincronizarComRede(ctx)
	if err != nil {
		t.Fatalf("sincronizacao nao deveria falhar quando apenas um par esta adulterado: %v", err)
	}
	if atualizada {
		t.Fatal("empresa-a jamais pode adotar uma cadeia mais longa com transacao/assinatura adulterada")
	}
}

func Test2PCComEscrowEntrePrepareECommitERollbackSeSemSaldo(t *testing.T) {
	nos, roteador := criarRede3NosTeste(t)
	ctx := context.Background()

	motoristaA, _ := ledger.GerarParChaves()
	motoristaB, _ := ledger.GerarParChaves()
	passageiro, _ := ledger.GerarParChaves()

	caronaA, _ := domain.NovaCarona("empresa-a", "car-a", "mot-a", time.Now().Add(4*time.Hour), []string{"Feira", "Alagoinhas"}, 4, []int64{100}, []int{60})
	caronaB, _ := domain.NovaCarona("empresa-b", "car-b", "mot-b", time.Now().Add(6*time.Hour), []string{"Alagoinhas", "Salvador"}, 4, []int64{150}, []int{90})
	_ = nos["empresa-a"].catalogo.Adicionar(caronaA)
	_ = nos["empresa-b"].catalogo.Adicionar(caronaB)

	parceirosDeA := map[string]config.Parceiro{
		"empresa-b": {ID: "empresa-b", URLBase: nos["empresa-b"].url},
		"empresa-c": {ID: "empresa-c", URLBase: nos["empresa-c"].url},
	}
	httpClient := &http.Client{Transport: roteador}

	coordA := NovoCoordenadorTransacao("empresa-a", nos["empresa-a"].catalogo, parceirosDeA, httpClient)
	coordA.ConfigurarConsenso(nos["empresa-a"].motor)

	refs := []domain.ReferenciaTrecho{
		{EmpresaID: "empresa-a", CaronaID: "car-a", Ordem: 0},
		{EmpresaID: "empresa-b", CaronaID: "car-b", Ordem: 0},
	}
	infoSemSaldo := &InfoPagamentoEscrow{
		ChavesPassageiro: passageiro,
		Nonce:            1,
		ValorTotal:       250,
		Trechos: []ledger.TrechoEscrow{
			{MotoristaPubKey: motoristaA.ChavePublica, EmpresaID: "empresa-a", Valor: 100},
			{MotoristaPubKey: motoristaB.ChavePublica, EmpresaID: "empresa-b", Valor: 150},
		},
		InicioViagem: time.Now().Add(4 * time.Hour).Unix(),
	}

	// 1. Sem saldo no ledger: Prepare dos assentos passa, ledger falha -> 2PC aborta os assentos em A e B!
	_, err := coordA.ReservarItinerarioComEscrow(ctx, "res-sem-saldo", "pass-1", 1, refs, infoSemSaldo)
	if err == nil || !strings.Contains(err.Error(), "saldo insuficiente") {
		t.Fatalf("esperava falha por saldo insuficiente na blockchain, obtido: %v", err)
	}
	if caronaA.Trechos()[0].AssentosDisponiveis != 4 || caronaB.Trechos()[0].AssentosDisponiveis != 4 {
		t.Fatalf("assentos deveriam ter sofrido rollback em A e B: A=%d B=%d",
			caronaA.Trechos()[0].AssentosDisponiveis, caronaB.Trechos()[0].AssentosDisponiveis)
	}

	// 2. Credita 300 tokens ao passageiro e tenta novamente -> Prepare + ESCROW_LOCK + Commit!
	txCred := assinarTxTeste(t, "cred-pass", ledger.TipoCredito, passageiro, 1, time.Now().Unix(), ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   300,
		Motivo:  "deposito",
	})
	if _, err := nos["empresa-a"].motor.SubmeterTransacoes(ctx, []ledger.Transacao{txCred}); err != nil {
		t.Fatalf("erro ao creditar passageiro: %v", err)
	}

	infoComSaldo := &InfoPagamentoEscrow{
		ChavesPassageiro: passageiro,
		Nonce:            2,
		ValorTotal:       250,
		Trechos:          infoSemSaldo.Trechos,
		InicioViagem:     infoSemSaldo.InicioViagem,
	}
	reserva, err := coordA.ReservarItinerarioComEscrow(ctx, "res-ok", "pass-1", 1, refs, infoComSaldo)
	if err != nil {
		t.Fatalf("nao esperava erro na reserva com saldo: %v", err)
	}
	if !reserva.EstaConfirmada() {
		t.Fatal("reserva deveria estar confirmada")
	}
	if caronaA.Trechos()[0].AssentosDisponiveis != 3 || caronaB.Trechos()[0].AssentosDisponiveis != 3 {
		t.Fatalf("assentos deveriam ter sido debitados em A e B: A=%d B=%d",
			caronaA.Trechos()[0].AssentosDisponiveis, caronaB.Trechos()[0].AssentosDisponiveis)
	}
	for id, no := range nos {
		if saldo := no.cadeia.ObterSaldo(passageiro.ChavePublica); saldo != 50 {
			t.Fatalf("saldo restante em %s esperado 50, obtido %d", id, saldo)
		}
		esc, existe := no.cadeia.ObterEscrow("res-ok")
		if !existe || esc.Status != ledger.EscrowTravado {
			t.Fatalf("escrow res-ok em %s deveria estar TRAVADO: existe=%v status=%s", id, existe, esc.Status)
		}
	}
}
