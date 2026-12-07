package main

import (
	"bufio"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"

	"vaijunto/internal/clienttcp"
	"vaijunto/internal/protocol"
)

type registroRequisicao struct {
	Operacao string
	Dados    json.RawMessage
}

func iniciarServidorMockPassageiro(t *testing.T, handler func(req protocol.Requisicao) protocol.Resposta) (string, func()) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("erro ao abrir listener TCP: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				dec := json.NewDecoder(c)
				enc := json.NewEncoder(c)
				for {
					var req protocol.Requisicao
					if err := dec.Decode(&req); err != nil {
						return
					}
					resp := handler(req)
					resp.Versao = protocol.VersaoAtual
					resp.ID = req.ID
					if err := enc.Encode(resp); err != nil {
						return
					}
				}
			}(conn)
		}
	}()

	return ln.Addr().String(), func() {
		ln.Close()
		wg.Wait()
	}
}

func TestOperacoesBlockchainPassageiro(t *testing.T) {
	var mu sync.Mutex
	var recebidas []registroRequisicao

	pubKey64 := strings.Repeat("ab", 32)
	endereco, fechar := iniciarServidorMockPassageiro(t, func(req protocol.Requisicao) protocol.Resposta {
		mu.Lock()
		recebidas = append(recebidas, registroRequisicao{Operacao: req.Operacao, Dados: req.Dados})
		mu.Unlock()

		switch req.Operacao {
		case "depositar_tokens":
			dados, _ := json.Marshal(protocol.CarteiraUsuario{
				UsuarioID:    "pass-1",
				ChavePublica: pubKey64,
				Saldo:        50,
				NonceAtual:   1,
			})
			return protocol.Resposta{Sucesso: true, Codigo: "ok", Mensagem: "ok", Dados: dados}
		case "sacar_tokens":
			dados, _ := json.Marshal(protocol.CarteiraUsuario{
				UsuarioID:    "pass-1",
				ChavePublica: pubKey64,
				Saldo:        30,
				NonceAtual:   2,
			})
			return protocol.Resposta{Sucesso: true, Codigo: "ok", Mensagem: "ok", Dados: dados}
		case "consultar_carteira":
			dados, _ := json.Marshal(protocol.CarteiraUsuario{
				UsuarioID:    "pass-1",
				ChavePublica: pubKey64,
				Saldo:        30,
				NonceAtual:   2,
			})
			return protocol.Resposta{Sucesso: true, Codigo: "ok", Mensagem: "ok", Dados: dados}
		case "concluir_viagem", "registrar_reputacao":
			return protocol.Resposta{Sucesso: true, Codigo: "ok", Mensagem: "ok"}
		case "consultar_reputacao":
			dados, _ := json.Marshal(protocol.ResumoReputacao{
				UsuarioID:       "mot-1",
				ChavePublica:    pubKey64,
				TotalAvaliacoes: 1,
				MediaNotas:      5.0,
			})
			return protocol.Resposta{Sucesso: true, Codigo: "ok", Mensagem: "ok", Dados: dados}
		default:
			return protocol.Resposta{Sucesso: false, Codigo: "erro", Mensagem: "desconhecido"}
		}
	})
	defer fechar()

	t.Setenv("VAIJUNTO_SERVER", endereco)
	cliente, err := clienttcp.Conectar()
	if err != nil {
		t.Fatalf("erro ao conectar cliente TCP: %v", err)
	}
	defer cliente.Fechar()

	// 1. Depositar 50 reais, sacar 20 reais, consultar carteira e concluir viagem via menu.
	leitor := bufio.NewReader(strings.NewReader("5\n50\nrecarga\n6\n20\npix\n4\n7\nres-1\n0\n"))
	executarMenuPassageiro(leitor, cliente)

	// 2. Registrar avaliacao e consultar reputacao usando chave hex de 64 chars.
	leitorRep := bufio.NewReader(strings.NewReader("res-1\n1\n5\nmot-1\notimo motorista\n"))
	registrarReputacao(leitorRep, cliente)

	leitorDen := bufio.NewReader(strings.NewReader("res-1\n3\n" + pubKey64 + "\natraso\n"))
	registrarReputacao(leitorDen, cliente)

	leitorCons := bufio.NewReader(strings.NewReader("mot-1\n"))
	consultarReputacao(leitorCons, cliente)

	mu.Lock()
	defer recebidasUnlock(&mu)
	if len(recebidas) != 7 {
		t.Fatalf("esperado 7 operacoes enviadas ao servidor, obteve %d", len(recebidas))
	}

	if recebidas[0].Operacao != "depositar_tokens" {
		t.Fatalf("esperava depositar_tokens, obteve %s", recebidas[0].Operacao)
	}
	var dep protocol.DepositarTokens
	_ = json.Unmarshal(recebidas[0].Dados, &dep)
	if dep.Valor != 50 || dep.Motivo != "recarga" {
		t.Fatalf("payload de deposito inesperado: %+v", dep)
	}

	if recebidas[1].Operacao != "sacar_tokens" {
		t.Fatalf("esperava sacar_tokens, obteve %s", recebidas[1].Operacao)
	}
	var saq protocol.SacarTokens
	_ = json.Unmarshal(recebidas[1].Dados, &saq)
	if saq.Valor != 20 || saq.Motivo != "pix" {
		t.Fatalf("payload de saque inesperado: %+v", saq)
	}

	if recebidas[2].Operacao != "consultar_carteira" {
		t.Fatalf("esperava consultar_carteira, obteve %s", recebidas[2].Operacao)
	}
	if recebidas[3].Operacao != "concluir_viagem" {
		t.Fatalf("esperava concluir_viagem, obteve %s", recebidas[3].Operacao)
	}

	var rep protocol.RegistrarReputacao
	_ = json.Unmarshal(recebidas[4].Dados, &rep)
	if rep.Categoria != "AVALIACAO" || rep.Nota != 5 || rep.AlvoUsuarioID != "mot-1" {
		t.Fatalf("payload de avaliacao inesperado: %+v", rep)
	}

	var den protocol.RegistrarReputacao
	_ = json.Unmarshal(recebidas[5].Dados, &den)
	if den.Categoria != "DENUNCIA" || den.AlvoPubKey != pubKey64 {
		t.Fatalf("payload de denuncia inesperado: %+v", den)
	}

	if recebidas[6].Operacao != "consultar_reputacao" {
		t.Fatalf("esperava consultar_reputacao, obteve %s", recebidas[6].Operacao)
	}
}

func TestAbreviarChaveEHelpersPassageiro(t *testing.T) {
	chaveCurta := "mot-1"
	if got := abreviarChave(chaveCurta); got != chaveCurta {
		t.Fatalf("chave curta nao deveria mudar: %s", got)
	}

	chaveLonga := strings.Repeat("a", 64)
	got := abreviarChave(chaveLonga)
	if len(got) != 19 || !strings.Contains(got, "...") {
		t.Fatalf("abreviacao inesperada: %s", got)
	}
}

func recebidasUnlock(mu *sync.Mutex) {
	mu.Unlock()
}
