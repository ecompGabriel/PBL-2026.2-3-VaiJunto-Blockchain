package main

import (
	"bufio"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"vaijunto/internal/clienttcp"
	"vaijunto/internal/protocol"
)

func TestConverterReaisParaCentavos(t *testing.T) {
	testes := []struct {
		texto    string
		esperado int64
	}{
		{texto: "15,50", esperado: 1550},
		{texto: "20.00", esperado: 2000},
		{texto: "7", esperado: 700},
		{texto: "3,5", esperado: 350},
	}

	for _, teste := range testes {
		centavos, err := converterReaisParaCentavos(teste.texto)
		if err != nil {
			t.Fatalf("não esperava erro para %s: %v", teste.texto, err)
		}

		if centavos != teste.esperado {
			t.Errorf("%s = %d centavos; esperava %d", teste.texto, centavos, teste.esperado)
		}
	}
}

func TestConverterReaisParaCentavosRejeitaFormatoInvalido(t *testing.T) {
	entradasInvalidas := []string{"-1", "1,", "10,500", "abc"}

	for _, entrada := range entradasInvalidas {
		_, err := converterReaisParaCentavos(entrada)
		if err == nil {
			t.Errorf("esperava erro para o preço inválido %s", entrada)
		}
	}
}

func TestConverterDataHoraParaRFC3339(t *testing.T) {
	horario, err := converterDataHoraParaRFC3339("17/09/2026", "08:00")
	if err != nil {
		t.Fatalf("não esperava erro ao converter data e horário: %v", err)
	}

	if horario != "2026-09-17T08:00:00-03:00" {
		t.Errorf("horário = %s; esperava 2026-09-17T08:00:00-03:00", horario)
	}
}

func TestConverterDataHoraParaRFC3339RejeitaFormatoInvalido(t *testing.T) {
	_, err := converterDataHoraParaRFC3339("17-09-2026", "8h")
	if err == nil {
		t.Error("esperava erro para data e horário em formato inválido")
	}
}

func TestValidarHorarioFuturo(t *testing.T) {
	agora := time.Date(2026, time.September, 15, 12, 0, 0, 0, time.UTC)

	err := validarHorarioFuturo("2026-09-15T13:00:00Z", agora)
	if err != nil {
		t.Fatalf("não esperava erro para horário futuro: %v", err)
	}

	err = validarHorarioFuturo("2026-09-15T11:00:00Z", agora)
	if err == nil {
		t.Error("esperava erro para horário no passado")
	}
}

func TestOperacoesBlockchainMotorista(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("erro ao abrir listener TCP: %v", err)
	}

	var mu sync.Mutex
	var operacoes []string
	var reputacoesEnviadas []protocol.RegistrarReputacao
	pubKey64 := strings.Repeat("cd", 32)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		dec := json.NewDecoder(conn)
		enc := json.NewEncoder(conn)
		for {
			var req protocol.Requisicao
			if err := dec.Decode(&req); err != nil {
				return
			}
			mu.Lock()
			operacoes = append(operacoes, req.Operacao)
			mu.Unlock()

			resp := protocol.Resposta{
				Versao:  protocol.VersaoAtual,
				ID:      req.ID,
				Sucesso: true,
			}

			switch req.Operacao {
			case "consultar_carteira":
				dados, _ := json.Marshal(protocol.CarteiraUsuario{
					UsuarioID:    "mot-1",
					ChavePublica: pubKey64,
					Saldo:        35,
					NonceAtual:   2,
				})
				resp.Dados = dados
			case "depositar_tokens":
				dados, _ := json.Marshal(protocol.CarteiraUsuario{
					UsuarioID:    "mot-1",
					ChavePublica: pubKey64,
					Saldo:        55,
					NonceAtual:   3,
				})
				resp.Mensagem = "depósito em reais creditado na carteira com sucesso"
				resp.Dados = dados
			case "sacar_tokens":
				dados, _ := json.Marshal(protocol.CarteiraUsuario{
					UsuarioID:    "mot-1",
					ChavePublica: pubKey64,
					Saldo:        45,
					NonceAtual:   4,
				})
				resp.Mensagem = "saque em reais realizado com sucesso"
				resp.Dados = dados
			case "registrar_reputacao":
				var rr protocol.RegistrarReputacao
				_ = json.Unmarshal(req.Dados, &rr)
				mu.Lock()
				reputacoesEnviadas = append(reputacoesEnviadas, rr)
				mu.Unlock()
				resp.Mensagem = "ocorrencia registrada no ledger"
			case "consultar_reputacao":
				dados, _ := json.Marshal(protocol.ResumoReputacao{
					ChavePublica:    pubKey64,
					TotalAvaliacoes: 2,
					MediaNotas:      4.5,
				})
				resp.Dados = dados
			}

			if err := enc.Encode(resp); err != nil {
				return
			}
		}
	}()

	t.Cleanup(func() {
		ln.Close()
		wg.Wait()
	})

	t.Setenv("VAIJUNTO_SERVER", ln.Addr().String())
	cliente, err := clienttcp.Conectar()
	if err != nil {
		t.Fatalf("erro ao conectar cliente mock: %v", err)
	}
	defer cliente.Fechar()

	// Fluxo do menu:
	// 4 (carteira) -> 5 (depositar 20) -> 6 (sacar 10) -> 7 (avaliacao nota 5) -> 7 (NO_SHOW) -> 8 (consultar reputacao) -> 0 (sair)
	entradas := strings.Join([]string{
		"4",
		"5", "20", "saldo motorista",
		"6", "10", "saque pix",
		"7", "res-10", "1", "5", "pass-1", "passageiro pontual",
		"7", "res-11", "2", "", "nao compareceu no embarque",
		"8", "",
		"0",
	}, "\n") + "\n"

	executarMenuMotorista(bufio.NewReader(strings.NewReader(entradas)), cliente)

	mu.Lock()
	defer mu.Unlock()

	if len(operacoes) != 6 {
		t.Fatalf("esperava 6 operacoes enviadas ao servidor, obtido %d: %v", len(operacoes), operacoes)
	}
	if operacoes[1] != "depositar_tokens" || operacoes[2] != "sacar_tokens" {
		t.Fatalf("esperava depositar_tokens e sacar_tokens nas posicoes 1 e 2, obtido %v", operacoes)
	}
	if len(reputacoesEnviadas) != 2 {
		t.Fatalf("esperava 2 registros de reputacao, obtido %d", len(reputacoesEnviadas))
	}
	if reputacoesEnviadas[0].Categoria != "AVALIACAO" || reputacoesEnviadas[0].Nota != 5 || reputacoesEnviadas[0].AlvoUsuarioID != "pass-1" {
		t.Fatalf("primeira reputacao inesperada: %+v", reputacoesEnviadas[0])
	}
	if reputacoesEnviadas[1].Categoria != "NO_SHOW" || reputacoesEnviadas[1].IDReserva != "res-11" {
		t.Fatalf("segunda reputacao inesperada: %+v", reputacoesEnviadas[1])
	}
}
