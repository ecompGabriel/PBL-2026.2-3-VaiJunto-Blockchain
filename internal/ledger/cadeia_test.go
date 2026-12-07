package ledger

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func criarTransacaoAssinada(t *testing.T, id string, tipo TipoTransacao, chaves ParChaves, nonce uint64, timestamp int64, payload any) Transacao {
	t.Helper()

	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("erro ao serializar payload: %v", err)
	}

	tx := Transacao{
		ID:        id,
		Tipo:      tipo,
		Origem:    chaves.ChavePublica,
		Nonce:     nonce,
		Timestamp: timestamp,
		Payload:   raw,
	}
	if err := AssinarTransacao(&tx, chaves.ChavePrivada); err != nil {
		t.Fatalf("erro ao assinar transacao: %v", err)
	}
	return tx
}

func TestCreditoEEscrowReleaseMultiTrecho(t *testing.T) {
	cadeia, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia: %v", err)
	}
	if len(cadeia.ObterBlocos()) != 1 {
		t.Fatalf("esperado 1 bloco inicial, obtido %d", len(cadeia.ObterBlocos()))
	}

	passageiro, _ := GerarParChaves()
	motorista1, _ := GerarParChaves()
	motorista2, _ := GerarParChaves()

	txCredito := criarTransacaoAssinada(t, "tx-1", TipoCredito, passageiro, 1, 1000, PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   100,
		Motivo:  "deposito",
	})
	b1 := NovoBloco(cadeia.UltimoBloco(), []Transacao{txCredito}, "empresa-a")
	if err := cadeia.AdicionarBloco(b1); err != nil {
		t.Fatalf("erro ao adicionar bloco 1: %v", err)
	}
	if got := cadeia.ObterSaldo(passageiro.ChavePublica); got != 100 {
		t.Fatalf("saldo esperado 100, obtido %d", got)
	}

	txLock := criarTransacaoAssinada(t, "tx-2", TipoEscrowLock, passageiro, 2, 1010, PayloadEscrowLock{
		ReservaID:  "res-1",
		ValorTotal: 80,
		Trechos: []TrechoEscrow{
			{MotoristaPubKey: motorista1.ChavePublica, EmpresaID: "empresa-a", Valor: 50},
			{MotoristaPubKey: motorista2.ChavePublica, EmpresaID: "empresa-b", Valor: 30},
		},
		InicioViagem: 20000,
	})
	b2 := NovoBloco(cadeia.UltimoBloco(), []Transacao{txLock}, "empresa-a")
	if err := cadeia.AdicionarBloco(b2); err != nil {
		t.Fatalf("erro ao adicionar bloco 2: %v", err)
	}
	if got := cadeia.ObterSaldo(passageiro.ChavePublica); got != 20 {
		t.Fatalf("saldo esperado 20 apos lock, obtido %d", got)
	}

	esc, ok := cadeia.ObterEscrow("res-1")
	if !ok || esc.Status != EscrowTravado {
		t.Fatalf("escrow deveria existir e estar TRAVADO, obtido ok=%v status=%s", ok, esc.Status)
	}

	txRelease := criarTransacaoAssinada(t, "tx-3", TipoEscrowRelease, passageiro, 3, 21000, PayloadEscrowRelease{
		ReservaID: "res-1",
	})
	b3 := NovoBloco(cadeia.UltimoBloco(), []Transacao{txRelease}, "empresa-b")
	if err := cadeia.AdicionarBloco(b3); err != nil {
		t.Fatalf("erro ao adicionar bloco 3: %v", err)
	}

	if got := cadeia.ObterSaldo(motorista1.ChavePublica); got != 50 {
		t.Fatalf("motorista1 esperado 50, obtido %d", got)
	}
	if got := cadeia.ObterSaldo(motorista2.ChavePublica); got != 30 {
		t.Fatalf("motorista2 esperado 30, obtido %d", got)
	}
	esc, _ = cadeia.ObterEscrow("res-1")
	if esc.Status != EscrowLiberado {
		t.Fatalf("esperado status LIBERADO, obtido %s", esc.Status)
	}
}

func TestCancelamentoGratuitoETardio(t *testing.T) {
	cadeia, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia: %v", err)
	}

	passageiro, _ := GerarParChaves()
	motorista1, _ := GerarParChaves()
	motorista2, _ := GerarParChaves()

	txCred := criarTransacaoAssinada(t, "c-1", TipoCredito, passageiro, 1, 1000, PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   200,
		Motivo:  "deposito",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txCred}, "empresa-a")); err != nil {
		t.Fatalf("erro ao creditar: %v", err)
	}

	// Cancelamento gratuito (>= 2h antes do inicio da viagem).
	inicioViagem := int64(50000)
	txLock1 := criarTransacaoAssinada(t, "l-1", TipoEscrowLock, passageiro, 2, 1000, PayloadEscrowLock{
		ReservaID:    "res-gratis",
		ValorTotal:   100,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista1.ChavePublica, EmpresaID: "empresa-a", Valor: 100}},
		InicioViagem: inicioViagem,
	})
	txCancelGratis := criarTransacaoAssinada(t, "x-1", TipoCancelamento, passageiro, 3, inicioViagem-PrazoCancelamentoGratuitoSegundos, PayloadCancelamento{
		ReservaID: "res-gratis",
		Motivo:    "imprevisto",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txLock1, txCancelGratis}, "empresa-a")); err != nil {
		t.Fatalf("erro no cancelamento gratuito: %v", err)
	}
	if got := cadeia.ObterSaldo(passageiro.ChavePublica); got != 200 {
		t.Fatalf("esperado reembolso integral (saldo 200), obtido %d", got)
	}
	if got := cadeia.ObterSaldo(motorista1.ChavePublica); got != 0 {
		t.Fatalf("motorista nao deveria receber em cancelamento gratuito, obtido %d", got)
	}

	// Cancelamento tardio (< 2h antes): retem 20% para os motoristas.
	txLock2 := criarTransacaoAssinada(t, "l-2", TipoEscrowLock, passageiro, 4, 1000, PayloadEscrowLock{
		ReservaID:  "res-tardio",
		ValorTotal: 100,
		Trechos: []TrechoEscrow{
			{MotoristaPubKey: motorista1.ChavePublica, EmpresaID: "empresa-a", Valor: 60},
			{MotoristaPubKey: motorista2.ChavePublica, EmpresaID: "empresa-b", Valor: 40},
		},
		InicioViagem: inicioViagem,
	})
	txCancelTardio := criarTransacaoAssinada(t, "x-2", TipoCancelamento, passageiro, 5, inicioViagem-600, PayloadCancelamento{
		ReservaID: "res-tardio",
		Motivo:    "atraso",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txLock2, txCancelTardio}, "empresa-a")); err != nil {
		t.Fatalf("erro no cancelamento tardio: %v", err)
	}

	// Saldo inicial era 200; travou 100, recebeu 80 de volta -> 180.
	if got := cadeia.ObterSaldo(passageiro.ChavePublica); got != 180 {
		t.Fatalf("passageiro deveria ter 180 apos multa de 20%%, obtido %d", got)
	}
	if got := cadeia.ObterSaldo(motorista1.ChavePublica); got != 12 {
		t.Fatalf("motorista1 deveria receber 12 (20%% de 60), obtido %d", got)
	}
	if got := cadeia.ObterSaldo(motorista2.ChavePublica); got != 8 {
		t.Fatalf("motorista2 deveria receber 8 (20%% de 40), obtido %d", got)
	}

	// Cancelamento tardio iniciado pelo motorista devolve 100% ao passageiro.
	txLock3 := criarTransacaoAssinada(t, "l-3", TipoEscrowLock, passageiro, 6, 1000, PayloadEscrowLock{
		ReservaID:    "res-mot-cancela",
		ValorTotal:   80,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista1.ChavePublica, EmpresaID: "empresa-a", Valor: 80}},
		InicioViagem: inicioViagem,
	})
	txCancelMotorista := criarTransacaoAssinada(t, "x-3", TipoCancelamento, motorista1, 1, inicioViagem-300, PayloadCancelamento{
		ReservaID: "res-mot-cancela",
		Motivo:    "imprevisto mecanico",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txLock3, txCancelMotorista}, "empresa-a")); err != nil {
		t.Fatalf("erro no cancelamento pelo motorista: %v", err)
	}
	if got := cadeia.ObterSaldo(passageiro.ChavePublica); got != 180 {
		t.Fatalf("passageiro deveria receber reembolso integral (180), obtido %d", got)
	}
}

func TestRejeitaReplaySaldoInsuficienteEAvaliacao(t *testing.T) {
	cadeia, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia: %v", err)
	}

	passageiro, _ := GerarParChaves()
	motorista, _ := GerarParChaves()

	txCred := criarTransacaoAssinada(t, "tx-dup", TipoCredito, passageiro, 1, 1000, PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   50,
		Motivo:  "deposito",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txCred}, "empresa-a")); err != nil {
		t.Fatalf("erro ao adicionar credito: %v", err)
	}

	// Replay com mesmo ID deve falhar.
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txCred}, "empresa-a")); err == nil {
		t.Fatal("esperava erro ao reprocessar transacao com mesmo ID")
	}

	// Nonce repetido (1) com ID diferente tambem deve falhar.
	txNonceRepetido := criarTransacaoAssinada(t, "tx-nonce-velho", TipoCredito, passageiro, 1, 1001, PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   50,
		Motivo:  "deposito",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txNonceRepetido}, "empresa-a")); err == nil {
		t.Fatal("esperava erro por nonce repetido")
	}

	// Saldo insuficiente no escrow deve falhar sem alterar saldo nem nonce.
	txSemSaldo := criarTransacaoAssinada(t, "tx-sem-saldo", TipoEscrowLock, passageiro, 2, 1002, PayloadEscrowLock{
		ReservaID:    "res-falha",
		ValorTotal:   999,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista.ChavePublica, EmpresaID: "empresa-a", Valor: 999}},
		InicioViagem: 99999,
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txSemSaldo}, "empresa-a")); err == nil {
		t.Fatal("esperava erro por saldo insuficiente")
	}
	if got := cadeia.ObterNonce(passageiro.ChavePublica); got != 1 {
		t.Fatalf("nonce nao deveria ter avancado apos falha, obtido %d", got)
	}

	// Cria e conclui uma viagem real entre passageiro e motorista para testar avaliacoes.
	txLock := criarTransacaoAssinada(t, "tx-lock-real", TipoEscrowLock, passageiro, 2, 1003, PayloadEscrowLock{
		ReservaID:    "res-real",
		ValorTotal:   30,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista.ChavePublica, EmpresaID: "empresa-a", Valor: 30}},
		InicioViagem: 5000,
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txLock}, "empresa-a")); err != nil {
		t.Fatalf("erro ao travar escrow: %v", err)
	}

	// Avaliar antes de concluir a viagem (escrow ainda TRAVADO) deve falhar.
	txAvalCedo := criarTransacaoAssinada(t, "tx-aval-cedo", TipoAvaliacao, passageiro, 3, 1004, PayloadAvaliacao{
		Alvo:       motorista.ChavePublica,
		ReservaID:  "res-real",
		Categoria:  "AVALIACAO",
		Nota:       5,
		Comentario: "viagem nem acabou",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txAvalCedo}, "empresa-a")); err == nil {
		t.Fatal("esperava erro ao avaliar viagem antes da liberacao do escrow")
	}

	// Conclui a viagem (ESCROW_RELEASE).
	txRelease := criarTransacaoAssinada(t, "tx-rel-real", TipoEscrowRelease, passageiro, 3, 6000, PayloadEscrowRelease{
		ReservaID: "res-real",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txRelease}, "empresa-a")); err != nil {
		t.Fatalf("erro ao liberar escrow: %v", err)
	}

	// Terceiro que nao viajou tentando avaliar o motorista deve ser rejeitado.
	impostor, _ := GerarParChaves()
	txImpostor := criarTransacaoAssinada(t, "tx-aval-impostor", TipoAvaliacao, impostor, 1, 6001, PayloadAvaliacao{
		Alvo:       motorista.ChavePublica,
		ReservaID:  "res-real",
		Categoria:  "AVALIACAO",
		Nota:       1,
		Comentario: "ataque de reputacao",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txImpostor}, "empresa-a")); err == nil {
		t.Fatal("esperava erro quando usuario que nao participou da viagem tenta avaliar")
	}

	// Avaliacao com nota fora de 1..5 deve falhar.
	txAvalRuim := criarTransacaoAssinada(t, "tx-aval-ruim", TipoAvaliacao, passageiro, 4, 6002, PayloadAvaliacao{
		Alvo:       motorista.ChavePublica,
		ReservaID:  "res-real",
		Categoria:  "AVALIACAO",
		Nota:       6,
		Comentario: "nota invalida",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txAvalRuim}, "empresa-a")); err == nil {
		t.Fatal("esperava erro para nota fora do intervalo 1..5")
	}

	// Avaliacao legitima apos conclusao da viagem deve ser aceita.
	txAvalBoa := criarTransacaoAssinada(t, "tx-aval-boa", TipoAvaliacao, passageiro, 4, 6003, PayloadAvaliacao{
		Alvo:       motorista.ChavePublica,
		ReservaID:  "res-real",
		Categoria:  "AVALIACAO",
		Nota:       5,
		Comentario: "excelente viagem",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txAvalBoa}, "empresa-a")); err != nil {
		t.Fatalf("avaliacao valida deveria ser aceita: %v", err)
	}
}

func TestValidarTransacaoEPropostaBlocoSemAlterarEstado(t *testing.T) {
	cadeia, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia: %v", err)
	}

	usuario, _ := GerarParChaves()
	tx := criarTransacaoAssinada(t, "tx-sim", TipoCredito, usuario, 1, 1000, PayloadCredito{
		Destino: usuario.ChavePublica,
		Valor:   40,
		Motivo:  "deposito",
	})

	if err := cadeia.ValidarTransacao(tx); err != nil {
		t.Fatalf("transacao valida rejeitada na simulacao: %v", err)
	}
	proposta := NovoBloco(cadeia.UltimoBloco(), []Transacao{tx}, "empresa-a")
	if err := cadeia.ValidarPropostaBloco(proposta); err != nil {
		t.Fatalf("proposta de bloco valida rejeitada: %v", err)
	}

	// Nenhum efeito colateral deve ocorrer antes de AdicionarBloco.
	if got := cadeia.ObterSaldo(usuario.ChavePublica); got != 0 {
		t.Fatalf("saldo deveria continuar 0 apos pre-validacao, obtido %d", got)
	}
	if len(cadeia.ObterBlocos()) != 1 {
		t.Fatalf("cadeia deveria continuar com 1 bloco apos pre-validacao, obtido %d", len(cadeia.ObterBlocos()))
	}
}

func TestPersistenciaESubstituirCadeia(t *testing.T) {
	caminho := filepath.Join(t.TempDir(), "dados", "cadeia.json")
	cadeia1, err := NovaCadeia(caminho)
	if err != nil {
		t.Fatalf("erro ao criar cadeia persistida: %v", err)
	}

	usuario, _ := GerarParChaves()
	tx := criarTransacaoAssinada(t, "tx-p1", TipoCredito, usuario, 1, 1000, PayloadCredito{
		Destino: usuario.ChavePublica,
		Valor:   75,
		Motivo:  "deposito",
	})
	if err := cadeia1.AdicionarBloco(NovoBloco(cadeia1.UltimoBloco(), []Transacao{tx}, "empresa-a")); err != nil {
		t.Fatalf("erro ao adicionar bloco: %v", err)
	}

	// Recarrega do disco e verifica estado reconstruido.
	cadeiaRecarregada, err := NovaCadeia(caminho)
	if err != nil {
		t.Fatalf("erro ao recarregar cadeia do disco: %v", err)
	}
	if got := cadeiaRecarregada.ObterSaldo(usuario.ChavePublica); got != 75 {
		t.Fatalf("esperado saldo 75 apos recarregar do disco, obtido %d", got)
	}
	if got := cadeiaRecarregada.ObterNonce(usuario.ChavePublica); got != 1 {
		t.Fatalf("esperado nonce 1 apos recarregar, obtido %d", got)
	}

	// Outro no com cadeia menor adota a cadeia mais longa valida.
	cadeia2, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia2: %v", err)
	}
	if err := cadeia2.SubstituirCadeia(cadeia1.ObterBlocos()); err != nil {
		t.Fatalf("erro ao substituir por cadeia mais longa: %v", err)
	}
	if got := cadeia2.ObterSaldo(usuario.ChavePublica); got != 75 {
		t.Fatalf("cadeia2 deveria ter saldo 75 apos sincronizacao, obtido %d", got)
	}

	// Substituir por cadeia menor ou igual deve ser rejeitado.
	if err := cadeia2.SubstituirCadeia([]Bloco{NovoBlocoInicial()}); err == nil {
		t.Fatal("esperava rejeicao ao tentar substituir por cadeia menor")
	}
}

func TestSaqueValidoEInsuficiente(t *testing.T) {
	cadeia, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia: %v", err)
	}

	usuario, _ := GerarParChaves()
	terceiro, _ := GerarParChaves()

	txCred := criarTransacaoAssinada(t, "tx-dep-1", TipoCredito, usuario, 1, 1000, PayloadCredito{
		Destino: usuario.ChavePublica,
		Valor:   100,
		Motivo:  "deposito",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txCred}, "empresa-a")); err != nil {
		t.Fatalf("erro ao creditar reais: %v", err)
	}

	txSaque := criarTransacaoAssinada(t, "tx-saq-1", TipoSaque, usuario, 2, 1010, PayloadSaque{
		Origem: usuario.ChavePublica,
		Valor:  35,
		Motivo: "saque pix",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txSaque}, "empresa-a")); err != nil {
		t.Fatalf("erro no saque valido: %v", err)
	}
	if got := cadeia.ObterSaldo(usuario.ChavePublica); got != 65 {
		t.Fatalf("esperado saldo 65 reais apos saque de 35, obtido %d", got)
	}

	// Saque acima do saldo deve falhar sem alterar saldo nem nonce.
	txSaqueExcesso := criarTransacaoAssinada(t, "tx-saq-excesso", TipoSaque, usuario, 3, 1020, PayloadSaque{
		Origem: usuario.ChavePublica,
		Valor:  80,
		Motivo: "saque acima do saldo",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txSaqueExcesso}, "empresa-a")); err == nil {
		t.Fatal("esperava erro ao sacar valor maior que o saldo")
	}
	if got := cadeia.ObterSaldo(usuario.ChavePublica); got != 65 {
		t.Fatalf("saldo nao deveria mudar apos saque recusado, obtido %d", got)
	}
	if got := cadeia.ObterNonce(usuario.ChavePublica); got != 2 {
		t.Fatalf("nonce nao deveria mudar apos saque recusado, obtido %d", got)
	}

	// Terceiro tentando sacar da conta de outro usuario deve falhar.
	txSaqueTerceiro := criarTransacaoAssinada(t, "tx-saq-terceiro", TipoSaque, terceiro, 1, 1030, PayloadSaque{
		Origem: usuario.ChavePublica,
		Valor:  10,
		Motivo: "fraude",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txSaqueTerceiro}, "empresa-a")); err == nil {
		t.Fatal("esperava erro quando terceiro tenta sacar carteira alheia")
	}
}
