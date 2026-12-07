package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vaijunto/internal/ledger"
)

type roteadorAuditorMock struct {
	blocosPorURL map[string][]ledger.Bloco
	offline      map[string]bool
}

func (r *roteadorAuditorMock) RoundTrip(req *http.Request) (*http.Response, error) {
	base := fmt.Sprintf("%s://%s", req.URL.Scheme, req.URL.Host)
	if r.offline[base] {
		return nil, fmt.Errorf("nó %s offline", base)
	}
	blocos, ok := r.blocosPorURL[base]
	if !ok || req.URL.Path != "/api/v1/ledger/blocos" {
		rec := httptest.NewRecorder()
		rec.WriteHeader(http.StatusNotFound)
		return rec.Result(), nil
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", "application/json")
	rec.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(rec).Encode(blocos)
	return rec.Result(), nil
}

func criarTxAssinadaAuditorTeste(t *testing.T, id string, tipo ledger.TipoTransacao, chaves ledger.ParChaves, nonce uint64, ts int64, payload any) ledger.Transacao {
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
		Timestamp: ts,
		Payload:   raw,
	}
	if err := ledger.AssinarTransacao(&tx, chaves.ChavePrivada); err != nil {
		t.Fatalf("erro ao assinar tx: %v", err)
	}
	return tx
}

func montarCadeiaExemploAuditor(t *testing.T) ([]ledger.Bloco, ledger.ParChaves, ledger.ParChaves, ledger.ParChaves) {
	t.Helper()

	cad, err := ledger.NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia: %v", err)
	}

	passageiro, _ := ledger.GerarParChaves()
	motorista1, _ := ledger.GerarParChaves()
	motorista2, _ := ledger.GerarParChaves()

	txCred := criarTxAssinadaAuditorTeste(t, "tx-c1", ledger.TipoCredito, passageiro, 1, 1000, ledger.PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   100,
		Motivo:  "deposito",
	})
	txLock := criarTxAssinadaAuditorTeste(t, "tx-l1", ledger.TipoEscrowLock, passageiro, 2, 1100, ledger.PayloadEscrowLock{
		ReservaID:  "res-aud-1",
		ValorTotal: 80,
		Trechos: []ledger.TrechoEscrow{
			{MotoristaPubKey: motorista1.ChavePublica, EmpresaID: "empresa-a", Valor: 50},
			{MotoristaPubKey: motorista2.ChavePublica, EmpresaID: "empresa-b", Valor: 30},
		},
		InicioViagem: 5000,
	})
	if err := cad.AdicionarBloco(ledger.NovoBloco(cad.UltimoBloco(), []ledger.Transacao{txCred, txLock}, "empresa-a")); err != nil {
		t.Fatalf("erro no bloco 1: %v", err)
	}

	txRel := criarTxAssinadaAuditorTeste(t, "tx-r1", ledger.TipoEscrowRelease, passageiro, 3, 6000, ledger.PayloadEscrowRelease{
		ReservaID: "res-aud-1",
	})
	txSaque := criarTxAssinadaAuditorTeste(t, "tx-s1", ledger.TipoSaque, motorista1, 1, 6050, ledger.PayloadSaque{
		Origem: motorista1.ChavePublica,
		Valor:  10,
		Motivo: "saque pix",
	})
	txAval, err := ledger.NovaTransacaoReputacao("tx-a1", passageiro, 4, 6100, motorista2.ChavePublica, "res-aud-1", ledger.CategoriaAvaliacao, 5, "excelente trecho")
	if err != nil {
		t.Fatalf("erro ao criar avaliacao: %v", err)
	}
	if err := cad.AdicionarBloco(ledger.NovoBloco(cad.UltimoBloco(), []ledger.Transacao{txRel, txSaque, txAval}, "empresa-b")); err != nil {
		t.Fatalf("erro no bloco 2: %v", err)
	}

	return cad.ObterBlocos(), passageiro, motorista1, motorista2
}

func TestAuditarRedeDetectaNoAdulteradoENoOffline(t *testing.T) {
	blocosIntegros, passageiro, motorista1, motorista2 := montarCadeiaExemploAuditor(t)

	// Cria uma copia adulterada para o no C.
	cadTemp, _ := ledger.NovaCadeia("")
	_ = cadTemp.SubstituirCadeia(blocosIntegros)
	blocosAdulterados := cadTemp.ObterBlocos()
	blocosAdulterados[1].Transacoes[0].ID = "tx-adulterada"

	mock := &roteadorAuditorMock{
		blocosPorURL: map[string][]ledger.Bloco{
			"http://empresa-a:3090": blocosIntegros,
			"http://empresa-c:3090": blocosAdulterados,
		},
		offline: map[string]bool{
			"http://empresa-b:3090": true,
		},
	}

	auditor := NovoAuditorConsorcio(
		[]string{"http://empresa-a:3090", "http://empresa-b:3090", "http://empresa-c:3090"},
		&http.Client{Transport: mock},
	)

	rel, err := auditor.AuditarRede(context.Background())
	if err != nil {
		t.Fatalf("auditoria deveria encontrar no integro mesmo com B offline e C fraudado: %v", err)
	}
	if rel.FonteCanonica != "http://empresa-a:3090" {
		t.Fatalf("esperava fonte canonica empresa-a, obteve %s", rel.FonteCanonica)
	}
	if len(rel.Nos) != 3 {
		t.Fatalf("esperado diagnostico dos 3 nos, obteve %d", len(rel.Nos))
	}
	if !rel.Nos[0].Online || !rel.Nos[0].Integro {
		t.Fatalf("empresa-a deveria constar online e integra: %+v", rel.Nos[0])
	}
	if rel.Nos[1].Online {
		t.Fatalf("empresa-b deveria constar offline: %+v", rel.Nos[1])
	}
	if !rel.Nos[2].Online || rel.Nos[2].Integro {
		t.Fatalf("empresa-c deveria constar online e adulterada: %+v", rel.Nos[2])
	}

	// Audita o itinerario sem depender da empresa B.
	audItin, err := AuditarItinerario(rel.Cadeia, "res-aud-1")
	if err != nil {
		t.Fatalf("erro ao auditar itinerario: %v", err)
	}
	if !audItin.Encontrado || audItin.Escrow.Status != ledger.EscrowLiberado || len(audItin.Eventos) != 3 {
		t.Fatalf("auditoria de itinerario inesperada: %+v", audItin)
	}

	// Audita saldo e reputacao dos usuarios envolvidos.
	audPass, err := AuditarUsuario(rel.Cadeia, passageiro.ChavePublica)
	if err != nil {
		t.Fatalf("erro ao auditar passageiro: %v", err)
	}
	if audPass.SaldoAtual != 20 || len(audPass.Movimentacoes) != 2 {
		t.Fatalf("auditoria do passageiro inesperada: saldo=%d movs=%d", audPass.SaldoAtual, len(audPass.Movimentacoes))
	}

	audMot1, _ := AuditarUsuario(rel.Cadeia, motorista1.ChavePublica)
	if audMot1.SaldoAtual != 40 || len(audMot1.Movimentacoes) != 2 || audMot1.Movimentacoes[1].Tipo != string(ledger.TipoSaque) || audMot1.Movimentacoes[1].ValorDelta != -10 {
		t.Fatalf("auditoria esperada do motorista1 com saque de -10 e saldo 40, obteve %+v", audMot1)
	}

	audMot2, _ := AuditarUsuario(rel.Cadeia, motorista2.ChavePublica)
	if audMot2.SaldoAtual != 30 || audMot2.Reputacao.MediaNotas != 5.0 || audMot2.Reputacao.TotalAvaliacoes != 1 {
		t.Fatalf("auditoria do motorista2 inesperada: %+v", audMot2)
	}

	// Testa o menu interativo do auditor passando por todas as opcoes.
	entrada := fmt.Sprintf("1\n2\nres-aud-1\n3\n%s\n4\n0\n", motorista1.ChavePublica)
	var saida bytes.Buffer
	executarMenuAuditor(bufio.NewReader(strings.NewReader(entrada)), &saida, auditor)
	textoSaida := saida.String()
	if !strings.Contains(textoSaida, "ÍNTEGRO") || !strings.Contains(textoSaida, "ADULTERADO/INVÁLIDO") || !strings.Contains(textoSaida, "res-aud-1") || !strings.Contains(textoSaida, "reais") {
		t.Fatalf("saida do menu auditor incompleta:\n%s", textoSaida)
	}
}
