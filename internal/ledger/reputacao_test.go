package ledger

import (
	"encoding/json"
	"testing"
)

func TestNovaTransacaoReputacaoEValidacoes(t *testing.T) {
	autor, _ := GerarParChaves()
	alvo, _ := GerarParChaves()

	// Impede autoavaliacao.
	if _, err := NovaTransacaoReputacao("rep-1", autor, 1, 1000, autor.ChavePublica, "res-1", CategoriaAvaliacao, 5, "otimo"); err == nil {
		t.Fatal("esperava erro ao tentar registrar reputacao para si mesmo")
	}

	// Impede nota fora do intervalo 1..5.
	if _, err := NovaTransacaoReputacao("rep-2", autor, 1, 1000, alvo.ChavePublica, "res-1", CategoriaAvaliacao, 6, "nota invalida"); err == nil {
		t.Fatal("esperava erro para nota maior que 5")
	}

	// Denuncia exige comentario explicativo e nota zero.
	if _, err := NovaTransacaoReputacao("rep-3", autor, 1, 1000, alvo.ChavePublica, "res-1", CategoriaDenuncia, 0, "   "); err == nil {
		t.Fatal("esperava erro para denuncia sem comentario")
	}

	// Ausencia no embarque (NO_SHOW) nao deve levar nota numerica.
	if _, err := NovaTransacaoReputacao("rep-4", autor, 1, 1000, alvo.ChavePublica, "res-1", CategoriaNoShow, 1, "faltou"); err == nil {
		t.Fatal("esperava erro para NO_SHOW com nota diferente de zero")
	}

	// Rejeita categoria desconhecida e nonce zero.
	if _, err := NovaTransacaoReputacao("rep-5", autor, 1, 1000, alvo.ChavePublica, "res-1", "ELOGIO", 5, "ok"); err == nil {
		t.Fatal("esperava erro para categoria invalida")
	}
	if _, err := NovaTransacaoReputacao("rep-6", autor, 0, 1000, alvo.ChavePublica, "res-1", CategoriaAvaliacao, 5, "ok"); err == nil {
		t.Fatal("esperava erro para nonce zero")
	}

	// Criacao valida normalizando categoria em minusculas e assinando com Ed25519.
	tx, err := NovaTransacaoReputacao("rep-ok", autor, 1, 2000, alvo.ChavePublica, "res-1", "avaliacao", 5, "excelente motorista")
	if err != nil {
		t.Fatalf("esperava criacao valida de transacao de reputacao, obteve erro: %v", err)
	}
	if tx.Tipo != TipoAvaliacao {
		t.Fatalf("tipo esperado %s, obtido %s", TipoAvaliacao, tx.Tipo)
	}
	if !VerificarTransacao(tx) {
		t.Fatal("assinatura Ed25519 da transacao de reputacao deveria ser valida")
	}

	var payload PayloadAvaliacao
	if err := json.Unmarshal(tx.Payload, &payload); err != nil {
		t.Fatalf("erro ao decodificar payload: %v", err)
	}
	if payload.Categoria != CategoriaAvaliacao || payload.Nota != 5 || payload.Alvo != alvo.ChavePublica {
		t.Fatalf("payload inesperado: %+v", payload)
	}
}

func TestConsultarReputacaoEHistoricoEntreEmpresas(t *testing.T) {
	cadeiaEmpresaA, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia da empresa A: %v", err)
	}
	cadeiaEmpresaB, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia da empresa B: %v", err)
	}

	passageiro1, _ := GerarParChaves()
	passageiro2, _ := GerarParChaves()
	motorista, _ := GerarParChaves()

	// Credita os dois passageiros.
	txCred1 := criarTransacaoAssinada(t, "c-1", TipoCredito, passageiro1, 1, 100, PayloadCredito{
		Destino: passageiro1.ChavePublica,
		Valor:   100,
		Motivo:  "deposito",
	})
	txCred2 := criarTransacaoAssinada(t, "c-2", TipoCredito, passageiro2, 1, 101, PayloadCredito{
		Destino: passageiro2.ChavePublica,
		Valor:   100,
		Motivo:  "deposito",
	})
	if err := cadeiaEmpresaA.AdicionarBloco(NovoBloco(cadeiaEmpresaA.UltimoBloco(), []Transacao{txCred1, txCred2}, "empresa-a")); err != nil {
		t.Fatalf("erro ao creditar passageiros: %v", err)
	}

	// Viagem 1 registrada na empresa-a: nota 5 para o motorista.
	txLock1 := criarTransacaoAssinada(t, "l-1", TipoEscrowLock, passageiro1, 2, 200, PayloadEscrowLock{
		ReservaID:    "res-1",
		ValorTotal:   40,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista.ChavePublica, EmpresaID: "empresa-a", Valor: 40}},
		InicioViagem: 5000,
	})
	txRel1 := criarTransacaoAssinada(t, "r-1", TipoEscrowRelease, passageiro1, 3, 6000, PayloadEscrowRelease{ReservaID: "res-1"})
	txAval1, err := NovaTransacaoReputacao("av-1", passageiro1, 4, 6100, motorista.ChavePublica, "res-1", CategoriaAvaliacao, 5, "pontual")
	if err != nil {
		t.Fatalf("erro ao criar av-1: %v", err)
	}
	if err := cadeiaEmpresaA.AdicionarBloco(NovoBloco(cadeiaEmpresaA.UltimoBloco(), []Transacao{txLock1, txRel1, txAval1}, "empresa-a")); err != nil {
		t.Fatalf("erro ao registrar viagem 1: %v", err)
	}

	// Viagem 2 registrada na empresa-b (motorista atuando em outra empresa): nota 3, denuncia e ausencia.
	txLock2 := criarTransacaoAssinada(t, "l-2", TipoEscrowLock, passageiro2, 2, 7000, PayloadEscrowLock{
		ReservaID:    "res-2",
		ValorTotal:   50,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista.ChavePublica, EmpresaID: "empresa-b", Valor: 50}},
		InicioViagem: 10000,
	})
	txRel2 := criarTransacaoAssinada(t, "r-2", TipoEscrowRelease, passageiro2, 3, 11000, PayloadEscrowRelease{ReservaID: "res-2"})
	txAval2, _ := NovaTransacaoReputacao("av-2", passageiro2, 4, 11100, motorista.ChavePublica, "res-2", CategoriaAvaliacao, 3, "atrasou na saida")
	txDen2, _ := NovaTransacaoReputacao("den-2", passageiro2, 5, 11200, motorista.ChavePublica, "res-2", CategoriaDenuncia, 0, "mudou rota sem avisar")
	txNoShow, _ := NovaTransacaoReputacao("ns-2", passageiro2, 6, 11300, motorista.ChavePublica, "res-2", CategoriaNoShow, 0, "nao apareceu no ponto")
	if err := cadeiaEmpresaA.AdicionarBloco(NovoBloco(cadeiaEmpresaA.UltimoBloco(), []Transacao{txLock2, txRel2, txAval2, txDen2, txNoShow}, "empresa-b")); err != nil {
		t.Fatalf("erro ao registrar viagem 2: %v", err)
	}

	// Consulta o historico publico do motorista na cadeia da empresa A.
	resumoA, err := ConsultarReputacao(cadeiaEmpresaA, motorista.ChavePublica)
	if err != nil {
		t.Fatalf("erro ao consultar reputacao: %v", err)
	}
	if resumoA.TotalAvaliacoes != 2 || resumoA.MediaNotas != 4.0 {
		t.Fatalf("esperado 2 avaliacoes e media 4.0, obtido total=%d media=%.2f", resumoA.TotalAvaliacoes, resumoA.MediaNotas)
	}
	if resumoA.TotalDenuncias != 1 || resumoA.TotalAusencias != 1 {
		t.Fatalf("esperado 1 denuncia e 1 ausencia, obtido denuncias=%d ausencias=%d", resumoA.TotalDenuncias, resumoA.TotalAusencias)
	}
	if len(resumoA.Registros) != 4 {
		t.Fatalf("esperado 4 registros no historico do motorista, obtido %d", len(resumoA.Registros))
	}
	if resumoA.Registros[0].EmpresaPropositora != "empresa-a" || resumoA.Registros[1].EmpresaPropositora != "empresa-b" {
		t.Fatalf("rastreabilidade de empresas propositoras incorreta: %+v", resumoA.Registros)
	}

	// Outro no (empresa B) sincroniza a cadeia e enxerga exatamente o mesmo historico do usuario.
	if err := cadeiaEmpresaB.SubstituirCadeia(cadeiaEmpresaA.ObterBlocos()); err != nil {
		t.Fatalf("erro ao sincronizar cadeia da empresa B: %v", err)
	}
	resumoB, err := ConsultarReputacao(cadeiaEmpresaB, motorista.ChavePublica)
	if err != nil {
		t.Fatalf("erro ao consultar reputacao na empresa B: %v", err)
	}
	if resumoB.MediaNotas != resumoA.MediaNotas || len(resumoB.Registros) != len(resumoA.Registros) {
		t.Fatalf("historico deveria ser identico entre empresas: A=%+v B=%+v", resumoA, resumoB)
	}

	// Consulta filtrada por reserva para auditoria de itinerario.
	daReserva2, err := ConsultarReputacaoPorReserva(cadeiaEmpresaA, "res-2")
	if err != nil {
		t.Fatalf("erro ao consultar reputacao por reserva: %v", err)
	}
	if len(daReserva2) != 3 {
		t.Fatalf("esperado 3 ocorrencias na res-2, obtido %d", len(daReserva2))
	}
}

func TestValidarAvaliacaoNaCadeiaEBloqueioDuplicidade(t *testing.T) {
	cadeia, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia: %v", err)
	}

	passageiro, _ := GerarParChaves()
	motorista, _ := GerarParChaves()
	impostor, _ := GerarParChaves()

	txCred := criarTransacaoAssinada(t, "c-1", TipoCredito, passageiro, 1, 100, PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   50,
		Motivo:  "deposito",
	})
	txLock := criarTransacaoAssinada(t, "l-1", TipoEscrowLock, passageiro, 2, 200, PayloadEscrowLock{
		ReservaID:    "res-unica",
		ValorTotal:   30,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista.ChavePublica, EmpresaID: "empresa-a", Valor: 30}},
		InicioViagem: 3000,
	})
	txRel := criarTransacaoAssinada(t, "r-1", TipoEscrowRelease, passageiro, 3, 4000, PayloadEscrowRelease{
		ReservaID: "res-unica",
	})
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{txCred, txLock, txRel}, "empresa-a")); err != nil {
		t.Fatalf("erro ao preparar viagem concluida: %v", err)
	}

	// Primeira avaliacao valida deve passar e ser gravada.
	tx1, err := NovaTransacaoReputacao("av-1", passageiro, 4, 4100, motorista.ChavePublica, "res-unica", CategoriaAvaliacao, 5, "otima carona")
	if err != nil {
		t.Fatalf("erro ao criar tx1: %v", err)
	}
	if err := ValidarAvaliacaoNaCadeia(cadeia, tx1); err != nil {
		t.Fatalf("primeira avaliacao valida deveria passar: %v", err)
	}
	if err := cadeia.AdicionarBloco(NovoBloco(cadeia.UltimoBloco(), []Transacao{tx1}, "empresa-a")); err != nil {
		t.Fatalf("erro ao gravar av-1: %v", err)
	}

	// Segunda avaliacao do mesmo passageiro na mesma reserva deve ser bloqueada.
	txDup, err := NovaTransacaoReputacao("av-dup", passageiro, 5, 4200, motorista.ChavePublica, "res-unica", CategoriaAvaliacao, 1, "tentando duplicar")
	if err != nil {
		t.Fatalf("erro ao criar txDup: %v", err)
	}
	if err := ValidarAvaliacaoNaCadeia(cadeia, txDup); err == nil {
		t.Fatal("esperava erro ao tentar avaliar o mesmo motorista duas vezes na mesma reserva")
	}

	// Impostor que nao participou da viagem tambem deve ser rejeitado.
	txImpostor, err := NovaTransacaoReputacao("av-imp", impostor, 1, 4300, motorista.ChavePublica, "res-unica", CategoriaAvaliacao, 1, "nao viajei")
	if err != nil {
		t.Fatalf("erro ao criar txImpostor: %v", err)
	}
	if err := ValidarAvaliacaoNaCadeia(cadeia, txImpostor); err == nil {
		t.Fatal("esperava rejeicao de avaliacao feita por quem nao viajou")
	}

	// Denuncia na mesma reserva apos avaliacao ainda e permitida por ser outra categoria.
	txDen, err := NovaTransacaoReputacao("den-1", passageiro, 5, 4400, motorista.ChavePublica, "res-unica", CategoriaDenuncia, 0, "cobranca indevida")
	if err != nil {
		t.Fatalf("erro ao criar txDen: %v", err)
	}
	if err := ValidarAvaliacaoNaCadeia(cadeia, txDen); err != nil {
		t.Fatalf("denuncia distinta da avaliacao deveria ser aceita: %v", err)
	}
}

func TestCancelamentoTardioContabilizadoNaReputacao(t *testing.T) {
	cadeia, err := NovaCadeia("")
	if err != nil {
		t.Fatalf("erro ao criar cadeia: %v", err)
	}

	passageiro, _ := GerarParChaves()
	motorista, _ := GerarParChaves()
	inicioViagem := int64(50000)

	txCred := criarTransacaoAssinada(t, "c-1", TipoCredito, passageiro, 1, 1000, PayloadCredito{
		Destino: passageiro.ChavePublica,
		Valor:   200,
		Motivo:  "deposito",
	})

	// Reserva 1: cancelada dentro do prazo (>= 2h antes) -> nao gera cancelamento tardio.
	txLock1 := criarTransacaoAssinada(t, "l-1", TipoEscrowLock, passageiro, 2, 2000, PayloadEscrowLock{
		ReservaID:    "res-no-prazo",
		ValorTotal:   50,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista.ChavePublica, EmpresaID: "empresa-a", Valor: 50}},
		InicioViagem: inicioViagem,
	})
	txCanc1 := criarTransacaoAssinada(t, "x-1", TipoCancelamento, passageiro, 3, inicioViagem-PrazoCancelamentoGratuitoSegundos, PayloadCancelamento{
		ReservaID: "res-no-prazo",
		Motivo:    "avisei antes",
	})

	// Reserva 2: cancelada com apenas 10 min de antecedencia -> gera CANCELAMENTO_TARDIO.
	txLock2 := criarTransacaoAssinada(t, "l-2", TipoEscrowLock, passageiro, 4, 2100, PayloadEscrowLock{
		ReservaID:    "res-atrasado",
		ValorTotal:   50,
		Trechos:      []TrechoEscrow{{MotoristaPubKey: motorista.ChavePublica, EmpresaID: "empresa-b", Valor: 50}},
		InicioViagem: inicioViagem,
	})
	txCanc2 := criarTransacaoAssinada(t, "x-2", TipoCancelamento, passageiro, 5, inicioViagem-600, PayloadCancelamento{
		ReservaID: "res-atrasado",
		Motivo:    "perdi a hora",
	})

	bloco := NovoBloco(cadeia.UltimoBloco(), []Transacao{txCred, txLock1, txCanc1, txLock2, txCanc2}, "empresa-a")
	if err := cadeia.AdicionarBloco(bloco); err != nil {
		t.Fatalf("erro ao adicionar bloco de cancelamentos: %v", err)
	}

	resumo, err := ConsultarReputacao(cadeia, passageiro.ChavePublica)
	if err != nil {
		t.Fatalf("erro ao consultar reputacao do passageiro: %v", err)
	}
	if resumo.TotalCancelamentosTardios != 1 {
		t.Fatalf("esperado exatamente 1 cancelamento tardio, obtido %d", resumo.TotalCancelamentosTardios)
	}
	if len(resumo.Registros) != 1 || resumo.Registros[0].Categoria != CategoriaCancelamentoTardio || resumo.Registros[0].ReservaID != "res-atrasado" {
		t.Fatalf("registro de cancelamento tardio inesperado: %+v", resumo.Registros)
	}
}
