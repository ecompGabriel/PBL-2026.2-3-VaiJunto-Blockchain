package auth

import (
	"path/filepath"
	"testing"

	"vaijunto/internal/ledger"
)

func TestGerenciadorRegistraEAutenticaUsuario(t *testing.T) {
	gerenciador := NovoGerenciadorUsuarios()

	err := gerenciador.Registrar("gabriel", "senha123", "passageiro")
	if err != nil {
		t.Fatalf("não esperava erro ao registrar: %v", err)
	}

	perfil, err := gerenciador.Autenticar("gabriel", "senha123")
	if err != nil {
		t.Fatalf("não esperava erro ao autenticar: %v", err)
	}
	if perfil != "passageiro" {
		t.Errorf("perfil = %s; esperava passageiro", perfil)
	}
}

func TestGerenciadorRejeitaSenhaIncorreta(t *testing.T) {
	gerenciador := NovoGerenciadorUsuarios()
	err := gerenciador.Registrar("gabriel", "senha123", "motorista")
	if err != nil {
		t.Fatalf("não esperava erro ao registrar: %v", err)
	}

	_, err = gerenciador.Autenticar("gabriel", "outra-senha")
	if err == nil {
		t.Error("esperava erro para senha incorreta")
	}
}

func TestGerenciadorGeraEPersisteChavesBlockchain(t *testing.T) {
	caminho := filepath.Join(t.TempDir(), "usuarios.json")
	gerenciador := NovoGerenciadorUsuariosComPersistencia(caminho)

	if err := gerenciador.Registrar("motorista1", "senha123", "motorista"); err != nil {
		t.Fatalf("erro ao registrar motorista: %v", err)
	}

	chaves, err := gerenciador.ObterChaves("motorista1")
	if err != nil {
		t.Fatalf("erro ao obter chaves: %v", err)
	}
	if chaves.ChavePublica == "" || chaves.ChavePrivada == "" {
		t.Fatal("chaves geradas nao podem ser vazias")
	}

	pub, err := gerenciador.ObterChavePublica("motorista1")
	if err != nil {
		t.Fatalf("erro ao obter chave publica: %v", err)
	}
	if pub != chaves.ChavePublica {
		t.Fatalf("chave publica divergente: %s != %s", pub, chaves.ChavePublica)
	}

	// Verifica busca reversa de usuarioID a partir da chave publica.
	idEncontrado, ok := gerenciador.ObterIDPorChavePublica(pub)
	if !ok || idEncontrado != "motorista1" {
		t.Fatalf("esperava encontrar motorista1 pela chave publica, obtido ok=%v id=%s", ok, idEncontrado)
	}
	if _, ok := gerenciador.ObterIDPorChavePublica("chave-inexistente"); ok {
		t.Fatal("nao deveria encontrar usuario para chave publica inexistente")
	}

	// Verifica que o par de chaves gerado consegue assinar e validar no ledger.
	ass, err := ledger.AssinarDados(chaves.ChavePrivada, []byte("teste-auth"))
	if err != nil || !ledger.VerificarAssinatura(pub, []byte("teste-auth"), ass) {
		t.Fatal("par de chaves do usuario nao assinou/verificou corretamente")
	}

	// Recarrega do disco e confirma que as mesmas chaves foram mantidas.
	recarregado := NovoGerenciadorUsuariosComPersistencia(caminho)
	chavesDisco, err := recarregado.ObterChaves("motorista1")
	if err != nil {
		t.Fatalf("erro ao obter chaves apos recarregar do disco: %v", err)
	}
	if chavesDisco.ChavePublica != chaves.ChavePublica || chavesDisco.ChavePrivada != chaves.ChavePrivada {
		t.Fatal("chaves nao foram preservadas corretamente no JSON em disco")
	}

	if _, err := gerenciador.ObterChaves("inexistente"); err == nil {
		t.Fatal("esperava erro ao buscar chaves de usuario inexistente")
	}
}
