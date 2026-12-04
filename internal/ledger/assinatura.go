package ledger

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
)

// ParChaves armazena o par Ed25519 codificado em hexadecimal para identificacao e assinatura.
type ParChaves struct {
	ChavePublica string `json:"chave_publica"`
	ChavePrivada string `json:"chave_privada"`
}

// GerarParChaves cria um novo par de chaves Ed25519 criptograficamente aleatorio.
func GerarParChaves() (ParChaves, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return ParChaves{}, err
	}

	return ParChaves{
		ChavePublica: hex.EncodeToString(pub),
		ChavePrivada: hex.EncodeToString(priv),
	}, nil
}

// AssinarDados assina um conjunto de bytes usando a chave privada Ed25519 em hexadecimal.
func AssinarDados(chavePrivadaHex string, dados []byte) (string, error) {
	privBytes, err := hex.DecodeString(chavePrivadaHex)
	if err != nil {
		return "", errors.New("chave privada hexadecimal inválida")
	}
	if len(privBytes) != ed25519.PrivateKeySize {
		return "", errors.New("tamanho da chave privada inválido")
	}

	assinatura := ed25519.Sign(ed25519.PrivateKey(privBytes), dados)
	return hex.EncodeToString(assinatura), nil
}

// VerificarAssinatura valida se a assinatura hexadecimal corresponde aos bytes e a chave publica.
func VerificarAssinatura(chavePublicaHex string, dados []byte, assinaturaHex string) bool {
	pubBytes, err := hex.DecodeString(chavePublicaHex)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return false
	}

	sigBytes, err := hex.DecodeString(assinaturaHex)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return false
	}

	return ed25519.Verify(ed25519.PublicKey(pubBytes), dados, sigBytes)
}

// AssinarTransacao preenche o campo Assinatura da transacao usando a chave privada do autor.
func AssinarTransacao(tx *Transacao, chavePrivadaHex string) error {
	if tx == nil {
		return errors.New("transação nula")
	}
	sig, err := AssinarDados(chavePrivadaHex, tx.DadosParaAssinar())
	if err != nil {
		return err
	}
	tx.Assinatura = sig
	return nil
}

// VerificarTransacao verifica a autenticidade e integridade da transacao com base em Origem.
func VerificarTransacao(tx Transacao) bool {
	if tx.Origem == "" || tx.Assinatura == "" {
		return false
	}
	return VerificarAssinatura(tx.Origem, tx.DadosParaAssinar(), tx.Assinatura)
}
