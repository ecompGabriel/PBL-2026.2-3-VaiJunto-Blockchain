package main

import (
	"sync/atomic"
	"testing"
)

func TestSimuladorComprovandoAusenciaDeOverbookingESaldoExato(t *testing.T) {
	// Cenario com 30 passageiros disputando exatamente 5 vagas em um itinerario multiempresa com blockchain.
	metricas := ExecutarCenarioCarga(30, nil)

	if metricas.Sucessos != 5 {
		t.Fatalf("esperava exatamente 5 sucessos (capacidade maxima), mas obteve %d", metricas.Sucessos)
	}
	if metricas.FalhasOuAbortos != 25 {
		t.Fatalf("esperava 25 abortos seguros por falta de vagas, mas obteve %d", metricas.FalhasOuAbortos)
	}
	if metricas.TokensMotoristaA != 5000 {
		t.Fatalf("motorista-a deveria receber 5000 tokens (5 x 1000), obteve %d", metricas.TokensMotoristaA)
	}
	if metricas.TokensMotoristaB != 7500 {
		t.Fatalf("motorista-b deveria receber 7500 tokens (5 x 1500), obteve %d", metricas.TokensMotoristaB)
	}
	if !metricas.ConservacaoTokensExata {
		t.Fatal("violacao na conservacao de tokens detectada (gasto duplo ou perda de saldo)")
	}
	if !metricas.CadeiasConsistentes {
		t.Fatal("as cadeias das 3 empresas deveriam convergir para o mesmo hash e altura")
	}

	t.Logf("Carga concluída: %d sucessos, %d abortos, %d blocos, MotoristaA=%d, MotoristaB=%d em %v",
		metricas.Sucessos, metricas.FalhasOuAbortos, metricas.BlocosConfirmados,
		metricas.TokensMotoristaA, metricas.TokensMotoristaB, metricas.TempoTotal)
}

func TestSimuladorComInjecaoDeFalhasERecuperacaoBlockchain(t *testing.T) {
	var falhasInjetadas int64
	metricas := ExecutarCenarioCarga(20, func(empresaID string) {
		atomic.AddInt64(&falhasInjetadas, 1)
	})

	if metricas.TotalRequisicoes != 20 {
		t.Errorf("total de requisicoes esperado 20, obteve %d", metricas.TotalRequisicoes)
	}
	if metricas.Sucessos > 5 {
		t.Fatalf("overbooking detectado durante falhas! Sucessos: %d", metricas.Sucessos)
	}
	if !metricas.ConservacaoTokensExata {
		t.Fatal("conservacao de tokens violada sob injecao de falhas")
	}
	if !metricas.CadeiasConsistentes {
		t.Fatal("as 3 empresas nao convergiram para o mesmo ledger apos recuperacao da Empresa B")
	}

	t.Logf("Simulação com falhas: %d quedas na Empresa B, %d confirmados, %d abortados, %d blocos sincronizados.",
		atomic.LoadInt64(&falhasInjetadas), metricas.Sucessos, metricas.FalhasOuAbortos, metricas.BlocosConfirmados)
}
