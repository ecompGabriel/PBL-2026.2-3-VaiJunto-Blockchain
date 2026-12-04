package ledger

import (
	"encoding/json"
	"testing"
)

func TestGerarParChavesEAssinarDados(t *testing.T) {
	chaves, err := GerarParChaves()
	if err != nil {
		t.Fatalf("erro ao gerar chaves: %v", err)
	}
	if chaves.ChavePublica == "" || chaves.ChavePrivada == "" {
		t.Fatal("chaves geradas nao podem ser vazias")
	}

	dados := []byte("mensagem-de-teste-vaijunto")
	sig, err := AssinarDados(chaves.ChavePrivada, dados)
	if err != nil {
		t.Fatalf("erro ao assinar dados: %v", err)
	}

	if !VerificarAssinatura(chaves.ChavePublica, dados, sig) {
		t.Fatal("assinatura valida deveria ser aceita")
	}

	if VerificarAssinatura(chaves.ChavePublica, []byte("mensagem-adulterada"), sig) {
		t.Fatal("assinatura deveria falhar para dados adulterados")
	}
}

func TestAssinarEVerificarTransacao(t *testing.T) {
	gabriel, err := GerarParChaves()
	if err != nil {
		t.Fatalf("erro ao gerar chaves do gabriel: %v", err)
	}
	atacante, err := GerarParChaves()
	if err != nil {
		t.Fatalf("erro ao gerar chaves do atacante: %v", err)
	}

	payload, _ := json.Marshal(PayloadCredito{
		Destino: gabriel.ChavePublica,
		Valor:   100,
		Motivo:  "deposito",
	})

	tx := Transacao{
		ID:        "tx-100",
		Tipo:      TipoCredito,
		Origem:    gabriel.ChavePublica,
		Nonce:     1,
		Timestamp: 1793923200,
		Payload:   payload,
	}

	if err := AssinarTransacao(&tx, gabriel.ChavePrivada); err != nil {
		t.Fatalf("erro ao assinar transacao: %v", err)
	}
	if !VerificarTransacao(tx) {
		t.Fatal("transacao assinada corretamente deveria ser valida")
	}

	// Tentativa de fraude: outro usuario tenta assinar se passando pelo Gabriel
	txFalsa := tx
	if err := AssinarTransacao(&txFalsa, atacante.ChavePrivada); err != nil {
		t.Fatalf("erro ao assinar transacao falsa: %v", err)
	}
	if VerificarTransacao(txFalsa) {
		t.Fatal("transacao assinada com chave privada de outro usuario deveria ser rejeitada")
	}

	// Tentativa de fraude: alterar o valor do payload apos a assinatura
	txAdulterada := tx
	txAdulterada.Payload = json.RawMessage(`{"destino":"` + gabriel.ChavePublica + `","valor":999999,"motivo":"deposito"}`)
	if VerificarTransacao(txAdulterada) {
		t.Fatal("transacao com payload adulterado deveria ser rejeitada")
	}
}
