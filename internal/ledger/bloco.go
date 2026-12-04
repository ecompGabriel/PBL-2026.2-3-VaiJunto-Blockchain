package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Bloco representa uma unidade imutavel da blockchain contendo um lote de transacoes.
type Bloco struct {
	Index              int64       `json:"index"`              // Número sequencial: 0, 1, 2...
	Timestamp          int64       `json:"timestamp"`          // Data/hora em Unix (auditoria)
	HashAnt            string      `json:"hash_ant"`           // Hash do bloco anterior (amarra a cadeia)
	Transacoes         []Transacao `json:"transacoes"`         // Lista de operações deste bloco
	EmpresasID         string      `json:"empresas_id"`        // Ex: "empresa-a" (quem propôs o bloco)
	Assinatura_Empresa string      `json:"assinatura_empresa"` // Assinatura da empresa propositora
	Hash               string      `json:"hash"`               // SHA-256 de tudo acima
}

const (
	// HashInicialAnterior e o hash anterior fixo do bloco inicial.
	HashInicialAnterior = "0000000000000000000000000000000000000000000000000000000000000000"
	// TimestampInicial e fixo para que todas as empresas gerem exatamente o mesmo Bloco 0.
	TimestampInicial int64 = 1793923200
)

// CalcularHash gera o SHA-256 deterministico do conteudo estrutural do bloco.
func (b Bloco) CalcularHash() string {
	txs := b.Transacoes
	if txs == nil {
		txs = []Transacao{}
	}
	txBytes, _ := json.Marshal(txs)
	conteudo := fmt.Sprintf("%d|%d|%s|%s|%s",
		b.Index,
		b.Timestamp,
		b.HashAnt,
		string(txBytes),
		b.EmpresasID,
	)
	soma := sha256.Sum256([]byte(conteudo))
	return hex.EncodeToString(soma[:])
}

// NovoBlocoInicial cria o bloco inicial deterministico compartilhado por todas as empresas.
func NovoBlocoInicial() Bloco {
	b := Bloco{
		Index:      0,
		Timestamp:  TimestampInicial,
		HashAnt:    HashInicialAnterior,
		Transacoes: []Transacao{},
		EmpresasID: "consorcio-inicial",
	}
	b.Hash = b.CalcularHash()
	return b
}

// NovoBloco cria um novo bloco encadeado ao bloco anterior informado.
func NovoBloco(anterior Bloco, transacoes []Transacao, empresasID string) Bloco {
	txs := make([]Transacao, len(transacoes))
	copy(txs, transacoes)
	b := Bloco{
		Index:      anterior.Index + 1,
		Timestamp:  time.Now().Unix(),
		HashAnt:    anterior.Hash,
		Transacoes: txs,
		EmpresasID: empresasID,
	}
	b.Hash = b.CalcularHash()
	return b
}

// ValidarEstrutura verifica se o hash salvo corresponde exatamente ao conteudo do bloco.
func (b Bloco) ValidarEstrutura() error {
	if b.Hash == "" {
		return errors.New("bloco sem hash")
	}
	esperado := b.CalcularHash()
	if b.Hash != esperado {
		return fmt.Errorf("hash do bloco %d invalido: esperado %s, obtido %s", b.Index, esperado, b.Hash)
	}
	return nil
}

// ValidarCadeia verifica a integridade sequencial e criptografica de toda a cadeia de blocos.
func ValidarCadeia(cadeia []Bloco) error {
	if len(cadeia) == 0 {
		return errors.New("cadeia vazia")
	}
	inicialEsperado := NovoBlocoInicial()
	if cadeia[0].Hash != inicialEsperado.Hash || cadeia[0].HashAnt != HashInicialAnterior {
		return errors.New("bloco inicial invalido ou adulterado")
	}
	if err := cadeia[0].ValidarEstrutura(); err != nil {
		return err
	}
	for i := 1; i < len(cadeia); i++ {
		atual := cadeia[i]
		anterior := cadeia[i-1]
		if atual.Index != anterior.Index+1 {
			return fmt.Errorf("indice fora de sequencia no bloco %d: esperado %d", atual.Index, anterior.Index+1)
		}
		if atual.HashAnt != anterior.Hash {
			return fmt.Errorf("encadeamento quebrado no bloco %d: hash_ant %s != hash anterior %s", atual.Index, atual.HashAnt, anterior.Hash)
		}
		if err := atual.ValidarEstrutura(); err != nil {
			return err
		}
	}
	return nil
}
