package ledger

import (
	"encoding/json"
	"testing"
)

func TestNovoBlocoInicialEDeterministico(t *testing.T) {
	b1 := NovoBlocoInicial()
	b2 := NovoBlocoInicial()

	if b1.Hash != b2.Hash {
		t.Fatalf("bloco inicial nao deterministico: %s != %s", b1.Hash, b2.Hash)
	}
	if err := ValidarCadeia([]Bloco{b1}); err != nil {
		t.Fatalf("cadeia apenas com bloco inicial deveria ser valida: %v", err)
	}
}

func TestValidarCadeiaDetectaAdulteracao(t *testing.T) {
	b0 := NovoBlocoInicial()
	b1 := NovoBloco(b0, []Transacao{
		{
			ID:        "tx-1",
			Tipo:      TipoCredito,
			Origem:    "empresa-a",
			Nonce:     1,
			Timestamp: 1793923201,
			Payload:   json.RawMessage(`{"destino":"user-1","valor":100,"motivo":"deposito"}`),
		},
	}, "empresa-a")
	b2 := NovoBloco(b1, []Transacao{}, "empresa-b")

	cadeia := []Bloco{b0, b1, b2}
	if err := ValidarCadeia(cadeia); err != nil {
		t.Fatalf("cadeia valida falhou na verificacao: %v", err)
	}

	// Adulteracao manual sem recalcular o hash do bloco 1
	cadeia[1].Transacoes[0].Payload = json.RawMessage(`{"destino":"user-1","valor":99999,"motivo":"deposito"}`)
	if err := ValidarCadeia(cadeia); err == nil {
		t.Fatal("esperava erro ao detectar adulteracao no bloco 1, mas passou")
	}

	// Mesmo recalculando o hash do bloco 1, o encadeamento com o bloco 2 quebra
	cadeia[1].Hash = cadeia[1].CalcularHash()
	if err := ValidarCadeia(cadeia); err == nil {
		t.Fatal("esperava erro de encadeamento quebrado no bloco 2, mas passou")
	}
}

func TestValidarCadeiaRejeitaIndiceForaDeSequencia(t *testing.T) {
	b0 := NovoBlocoInicial()
	b1 := NovoBloco(b0, []Transacao{}, "empresa-a")
	b1.Index = 3
	b1.Hash = b1.CalcularHash()

	if err := ValidarCadeia([]Bloco{b0, b1}); err == nil {
		t.Fatal("esperava erro para indice fora de sequencia, mas passou")
	}
}
