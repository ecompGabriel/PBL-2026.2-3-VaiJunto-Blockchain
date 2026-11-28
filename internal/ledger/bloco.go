package ledger

type Bloco struct {
	Index                int64       `json:"index"`                 // Número sequencial: 0, 1, 2...
	Timestamp            int64       `json:"timestamp"`             // Data/hora em Unix (auditoria)
	HashAnt              string      `json:"hash_ant"`              // Hash do bloco anterior (amarra a cadeia)
	Transacoes           []Transacao `json:"transacoes"`            // Lista de operações deste bloco
	ProposerID           string      `json:"proposer_id"`           // Ex: "empresa-a" (quem propôs o bloco)
	AssinaturaPropositor string      `json:"assinatura_propositor"` // Assinatura da empresa propositora
	Hash                 string      `json:"hash"`                  // SHA-256 de tudo acima
}
