package ledger

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestDadosParaAssinarIgnoraAssinatura(t *testing.T) {
	payload, err := json.Marshal(PayloadCredito{
		Destino: "pub-gabriel",
		Valor:   50,
		Motivo:  "deposito",
	})
	if err != nil {
		t.Fatalf("erro ao serializar payload: %v", err)
	}

	tx := Transacao{
		ID:        "tx-1",
		Tipo:      TipoCredito,
		Origem:    "pub-empresa-a",
		Nonce:     1,
		Timestamp: 1793923200,
		Payload:   payload,
	}

	antes := tx.DadosParaAssinar()
	tx.Assinatura = "assinatura-qualquer-hex"
	depois := tx.DadosParaAssinar()

	if !bytes.Equal(antes, depois) {
		t.Fatal("DadosParaAssinar nao deveria mudar quando o campo Assinatura e preenchido")
	}

	tx.Nonce = 2
	if bytes.Equal(antes, tx.DadosParaAssinar()) {
		t.Fatal("DadosParaAssinar deveria mudar quando o Nonce e alterado")
	}
}

func TestSerializacaoPayloadsTransacao(t *testing.T) {
	escrow := PayloadEscrowLock{
		ReservaID:  "res-10",
		ValorTotal: 45,
		Trechos: []TrechoEscrow{
			{MotoristaPubKey: "pub-mot-1", EmpresaID: "empresa-a", Valor: 20},
			{MotoristaPubKey: "pub-mot-2", EmpresaID: "empresa-b", Valor: 25},
		},
		InicioViagem: 1793930000,
	}

	raw, err := json.Marshal(escrow)
	if err != nil {
		t.Fatalf("erro ao serializar escrow: %v", err)
	}

	tx := Transacao{
		ID:        "tx-2",
		Tipo:      TipoEscrowLock,
		Origem:    "pub-pass-1",
		Nonce:     1,
		Timestamp: 1793923300,
		Payload:   raw,
	}

	txJSON, err := json.Marshal(tx)
	if err != nil {
		t.Fatalf("erro ao serializar transacao: %v", err)
	}

	var decodificada Transacao
	if err := json.Unmarshal(txJSON, &decodificada); err != nil {
		t.Fatalf("erro ao decodificar transacao: %v", err)
	}

	var escrowDec PayloadEscrowLock
	if err := json.Unmarshal(decodificada.Payload, &escrowDec); err != nil {
		t.Fatalf("erro ao decodificar payload escrow: %v", err)
	}

	if escrowDec.ReservaID != "res-10" || escrowDec.ValorTotal != 45 || len(escrowDec.Trechos) != 2 {
		t.Fatalf("dados decodificados nao conferem: %+v", escrowDec)
	}
}
