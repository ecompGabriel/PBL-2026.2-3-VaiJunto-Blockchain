package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"vaijunto/internal/ledger"
)

const (
	nosPadraoAuditor = "http://127.0.0.1:3091,http://127.0.0.1:3092,http://127.0.0.1:3093"
	timeoutAuditor   = 2 * time.Second
)

// DiagnosticoNo descreve o estado verificado de forma independente pelo auditor em um no.
type DiagnosticoNo struct {
	URL             string
	Online          bool
	Integro         bool
	Altura          int64
	TotalTransacoes int
	UltimoHash      string
	Erro            string
}

// RelatorioRede consolida a auditoria criptografica feita em todos os nos do consorcio.
type RelatorioRede struct {
	Nos           []DiagnosticoNo
	Cadeia        *ledger.Cadeia
	FonteCanonica string
}

// EventoItinerario representa um passo cronologico auditado para uma reserva na blockchain.
type EventoItinerario struct {
	BlocoIndex         int64
	EmpresaPropositora string
	TransacaoID        string
	Tipo               ledger.TipoTransacao
	OrigemPubKey       string
	Timestamp          int64
	Detalhes           string
}

// AuditoriaItinerario reune o historico completo e o estado de custodia de uma reserva.
type AuditoriaItinerario struct {
	ReservaID  string
	Encontrado bool
	Escrow     ledger.EstadoEscrow
	Eventos    []EventoItinerario
	Reputacao  []ledger.RegistroReputacao
}

// MovimentacaoSaldo descreve um lancamento financeiro que afetou o saldo de uma chave publica.
type MovimentacaoSaldo struct {
	BlocoIndex         int64
	EmpresaPropositora string
	TransacaoID        string
	Tipo               string
	ValorDelta         int64
	ReservaID          string
	Detalhe            string
	Timestamp          int64
}

// AuditoriaUsuario reune saldo, extrato financeiro e reputacao publica de uma chave publica.
type AuditoriaUsuario struct {
	ChavePublica  string
	SaldoAtual    int64
	NonceAtual    uint64
	Movimentacoes []MovimentacaoSaldo
	Reputacao     ledger.ResumoReputacao
}

// AuditorConsorcio consulta diretamente a API publica dos servidores sem precisar de conta de cliente.
type AuditorConsorcio struct {
	urlsNos     []string
	clienteHTTP *http.Client
}

// NovoAuditorConsorcio cria um auditor apontando para os nos REST configurados.
func NovoAuditorConsorcio(urlsNos []string, clienteHTTP *http.Client) *AuditorConsorcio {
	if clienteHTTP == nil {
		clienteHTTP = &http.Client{Timeout: timeoutAuditor}
	}

	limpos := make([]string, 0, len(urlsNos))
	for _, u := range urlsNos {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u != "" {
			limpos = append(limpos, u)
		}
	}

	return &AuditorConsorcio{
		urlsNos:     limpos,
		clienteHTTP: clienteHTTP,
	}
}

func main() {
	nosFlag := flag.String("nos", "", "Lista de URLs REST dos nós separadas por vírgula")
	reservaFlag := flag.String("reserva", "", "Audita diretamente o histórico de um ID de reserva e encerra")
	chaveFlag := flag.String("chave", "", "Audita saldo e reputação de uma chave pública e encerra")
	resumoFlag := flag.Bool("resumo", false, "Exibe o diagnóstico criptográfico dos nós e encerra")
	flag.Parse()

	urls := parseListaNos(*nosFlag)
	auditor := NovoAuditorConsorcio(urls, nil)
	ctx := context.Background()

	if *resumoFlag || *reservaFlag != "" || *chaveFlag != "" {
		relatorio, err := auditor.AuditarRede(ctx)
		imprimirDiagnosticoRede(os.Stdout, relatorio)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Erro na auditoria da rede: %v\n", err)
			os.Exit(1)
		}

		if *reservaFlag != "" {
			aud, err := AuditarItinerario(relatorio.Cadeia, *reservaFlag)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Erro ao auditar reserva: %v\n", err)
				os.Exit(1)
			}
			imprimirAuditoriaItinerario(os.Stdout, aud)
		}
		if *chaveFlag != "" {
			aud, err := AuditarUsuario(relatorio.Cadeia, *chaveFlag)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Erro ao auditar usuário: %v\n", err)
				os.Exit(1)
			}
			imprimirAuditoriaUsuario(os.Stdout, aud)
		}
		return
	}

	executarMenuAuditor(bufio.NewReader(os.Stdin), os.Stdout, auditor)
}

func parseListaNos(valorFlag string) []string {
	bruto := strings.TrimSpace(valorFlag)
	if bruto == "" {
		bruto = strings.TrimSpace(os.Getenv("VAIJUNTO_AUDITOR_NOS"))
	}
	if bruto == "" {
		bruto = nosPadraoAuditor
	}
	return strings.Split(bruto, ",")
}

func executarMenuAuditor(leitor *bufio.Reader, saida io.Writer, auditor *AuditorConsorcio) {
	ctx := context.Background()

	for {
		fmt.Fprintln(saida, "\nVaiJunto - Auditor Independente da Blockchain")
		fmt.Fprintln(saida, "1 - Verificar integridade e divergência entre nós")
		fmt.Fprintln(saida, "2 - Auditar histórico completo de um itinerário/reserva")
		fmt.Fprintln(saida, "3 - Auditar saldo, extrato e reputação de um usuário (chave pública)")
		fmt.Fprintln(saida, "4 - Listar todos os blocos da cadeia íntegra")
		fmt.Fprintln(saida, "0 - Sair")

		opcao := lerLinhaAuditor(leitor, saida, "Escolha: ")
		switch opcao {
		case "1":
			rel, err := auditor.AuditarRede(ctx)
			imprimirDiagnosticoRede(saida, rel)
			if err != nil {
				fmt.Fprintf(saida, "Aviso: %v\n", err)
			}
		case "2":
			reservaID := lerLinhaAuditor(leitor, saida, "ID da reserva/itinerário: ")
			if reservaID == "" {
				continue
			}
			rel, err := auditor.AuditarRede(ctx)
			if err != nil {
				fmt.Fprintf(saida, "Falha ao obter cadeia íntegra: %v\n", err)
				continue
			}
			aud, err := AuditarItinerario(rel.Cadeia, reservaID)
			if err != nil {
				fmt.Fprintf(saida, "Erro: %v\n", err)
				continue
			}
			imprimirAuditoriaItinerario(saida, aud)
		case "3":
			pubKey := lerLinhaAuditor(leitor, saida, "Chave pública (hex) do usuário: ")
			if pubKey == "" {
				continue
			}
			rel, err := auditor.AuditarRede(ctx)
			if err != nil {
				fmt.Fprintf(saida, "Falha ao obter cadeia íntegra: %v\n", err)
				continue
			}
			aud, err := AuditarUsuario(rel.Cadeia, pubKey)
			if err != nil {
				fmt.Fprintf(saida, "Erro: %v\n", err)
				continue
			}
			imprimirAuditoriaUsuario(saida, aud)
		case "4":
			rel, err := auditor.AuditarRede(ctx)
			if err != nil {
				fmt.Fprintf(saida, "Falha ao obter cadeia íntegra: %v\n", err)
				continue
			}
			imprimirBlocos(saida, rel.Cadeia)
		case "0":
			fmt.Fprintln(saida, "Auditor encerrado.")
			return
		default:
			fmt.Fprintln(saida, "Opção inválida.")
		}
	}
}

// AuditarRede consulta todos os nos, valida cada cadeia localmente e seleciona a maior cadeia integra.
func (a *AuditorConsorcio) AuditarRede(ctx context.Context) (RelatorioRede, error) {
	if len(a.urlsNos) == 0 {
		return RelatorioRede{}, errors.New("nenhum nó configurado para auditoria")
	}

	diagnosticos := make([]DiagnosticoNo, len(a.urlsNos))
	cadeiasValidadas := make([]*ledger.Cadeia, len(a.urlsNos))

	var wg sync.WaitGroup
	for i, baseURL := range a.urlsNos {
		wg.Add(1)
		go func(idx int, url string) {
			defer wg.Done()
			diag, cad := a.inspecionarNo(ctx, url)
			diagnosticos[idx] = diag
			cadeiasValidadas[idx] = cad
		}(i, baseURL)
	}
	wg.Wait()

	var melhorCadeia *ledger.Cadeia
	var melhorFonte string
	melhorBlocos := 0
	melhorTxs := -1

	for i, cad := range cadeiasValidadas {
		if cad == nil {
			continue
		}
		blocos := cad.ObterBlocos()
		txs := contarTransacoesBlocos(blocos)
		if len(blocos) > melhorBlocos || (len(blocos) == melhorBlocos && txs > melhorTxs) {
			melhorCadeia = cad
			melhorFonte = diagnosticos[i].URL
			melhorBlocos = len(blocos)
			melhorTxs = txs
		}
	}

	rel := RelatorioRede{
		Nos:           diagnosticos,
		Cadeia:        melhorCadeia,
		FonteCanonica: melhorFonte,
	}
	if melhorCadeia == nil {
		return rel, errors.New("nenhum nó retornou uma cadeia íntegra para auditoria")
	}
	return rel, nil
}

func (a *AuditorConsorcio) inspecionarNo(ctx context.Context, baseURL string) (DiagnosticoNo, *ledger.Cadeia) {
	diag := DiagnosticoNo{URL: baseURL}

	ctxTimeout, cancelar := context.WithTimeout(ctx, timeoutAuditor)
	defer cancelar()

	req, err := http.NewRequestWithContext(ctxTimeout, http.MethodGet, baseURL+"/api/v1/ledger/blocos", nil)
	if err != nil {
		diag.Erro = err.Error()
		return diag, nil
	}

	resp, err := a.clienteHTTP.Do(req)
	if err != nil {
		diag.Erro = err.Error()
		return diag, nil
	}
	defer resp.Body.Close()

	diag.Online = true
	if resp.StatusCode != http.StatusOK {
		diag.Erro = fmt.Sprintf("status HTTP inesperado: %d", resp.StatusCode)
		return diag, nil
	}

	var blocos []ledger.Bloco
	if err := json.NewDecoder(resp.Body).Decode(&blocos); err != nil {
		diag.Erro = fmt.Sprintf("JSON de blocos inválido: %v", err)
		return diag, nil
	}
	if len(blocos) == 0 {
		diag.Erro = "cadeia vazia"
		return diag, nil
	}

	diag.Altura = int64(len(blocos))
	diag.TotalTransacoes = contarTransacoesBlocos(blocos)
	diag.UltimoHash = blocos[len(blocos)-1].Hash

	cadeiaVerificada, err := reconstruirEValidarCadeia(blocos)
	if err != nil {
		diag.Erro = err.Error()
		return diag, nil
	}

	diag.Integro = true
	return diag, cadeiaVerificada
}

func reconstruirEValidarCadeia(blocos []ledger.Bloco) (*ledger.Cadeia, error) {
	if err := ledger.ValidarCadeia(blocos); err != nil {
		return nil, err
	}
	cadeia, err := ledger.NovaCadeia("")
	if err != nil {
		return nil, err
	}
	if len(blocos) > 1 {
		if err := cadeia.SubstituirCadeia(blocos); err != nil {
			return nil, err
		}
	}
	return cadeia, nil
}

func contarTransacoesBlocos(blocos []ledger.Bloco) int {
	total := 0
	for _, b := range blocos {
		total += len(b.Transacoes)
	}
	return total
}

// AuditarItinerario reconstroi toda a trilha financeira e de reputacao de uma reserva.
func AuditarItinerario(cadeia *ledger.Cadeia, reservaID string) (AuditoriaItinerario, error) {
	if cadeia == nil {
		return AuditoriaItinerario{}, errors.New("cadeia nula")
	}
	reservaID = strings.TrimSpace(reservaID)
	if reservaID == "" {
		return AuditoriaItinerario{}, errors.New("ID da reserva obrigatório")
	}

	aud := AuditoriaItinerario{
		ReservaID: reservaID,
		Eventos:   make([]EventoItinerario, 0),
	}
	if esc, ok := cadeia.ObterEscrow(reservaID); ok {
		aud.Encontrado = true
		aud.Escrow = esc
	}

	for _, bloco := range cadeia.ObterBlocos() {
		for _, tx := range bloco.Transacoes {
			switch tx.Tipo {
			case ledger.TipoEscrowLock:
				var p ledger.PayloadEscrowLock
				if json.Unmarshal(tx.Payload, &p) == nil && p.ReservaID == reservaID {
					aud.Eventos = append(aud.Eventos, EventoItinerario{
						BlocoIndex:         bloco.Index,
						EmpresaPropositora: bloco.EmpresasID,
						TransacaoID:        tx.ID,
						Tipo:               tx.Tipo,
						OrigemPubKey:       tx.Origem,
						Timestamp:          tx.Timestamp,
						Detalhes:           fmt.Sprintf("Bloqueio em escrow de R$ %d,00 (%d reais) em %d trecho(s)", p.ValorTotal, p.ValorTotal, len(p.Trechos)),
					})
				}
			case ledger.TipoEscrowRelease:
				var p ledger.PayloadEscrowRelease
				if json.Unmarshal(tx.Payload, &p) == nil && p.ReservaID == reservaID {
					aud.Eventos = append(aud.Eventos, EventoItinerario{
						BlocoIndex:         bloco.Index,
						EmpresaPropositora: bloco.EmpresasID,
						TransacaoID:        tx.ID,
						Tipo:               tx.Tipo,
						OrigemPubKey:       tx.Origem,
						Timestamp:          tx.Timestamp,
						Detalhes:           "Conclusão confirmada: valores distribuídos aos motoristas",
					})
				}
			case ledger.TipoCancelamento:
				var p ledger.PayloadCancelamento
				if json.Unmarshal(tx.Payload, &p) == nil && p.ReservaID == reservaID {
					aud.Eventos = append(aud.Eventos, EventoItinerario{
						BlocoIndex:         bloco.Index,
						EmpresaPropositora: bloco.EmpresasID,
						TransacaoID:        tx.ID,
						Tipo:               tx.Tipo,
						OrigemPubKey:       tx.Origem,
						Timestamp:          tx.Timestamp,
						Detalhes:           fmt.Sprintf("Cancelamento (%s)", p.Motivo),
					})
				}
			case ledger.TipoAvaliacao:
				var p ledger.PayloadAvaliacao
				if json.Unmarshal(tx.Payload, &p) == nil && p.ReservaID == reservaID {
					aud.Eventos = append(aud.Eventos, EventoItinerario{
						BlocoIndex:         bloco.Index,
						EmpresaPropositora: bloco.EmpresasID,
						TransacaoID:        tx.ID,
						Tipo:               tx.Tipo,
						OrigemPubKey:       tx.Origem,
						Timestamp:          tx.Timestamp,
						Detalhes:           fmt.Sprintf("%s para %s (nota=%d): %s", p.Categoria, abreviar(p.Alvo), p.Nota, p.Comentario),
					})
				}
			}
		}
	}

	rep, err := ledger.ConsultarReputacaoPorReserva(cadeia, reservaID)
	if err != nil {
		return AuditoriaItinerario{}, err
	}
	aud.Reputacao = rep
	if len(aud.Eventos) > 0 {
		aud.Encontrado = true
	}

	return aud, nil
}

// AuditarUsuario calcula o saldo, o historico financeiro e a reputacao publica de uma chave publica.
func AuditarUsuario(cadeia *ledger.Cadeia, pubKey string) (AuditoriaUsuario, error) {
	if cadeia == nil {
		return AuditoriaUsuario{}, errors.New("cadeia nula")
	}
	pubKey = strings.TrimSpace(pubKey)
	if pubKey == "" {
		return AuditoriaUsuario{}, errors.New("chave pública obrigatória")
	}

	rep, err := ledger.ConsultarReputacao(cadeia, pubKey)
	if err != nil {
		return AuditoriaUsuario{}, err
	}

	aud := AuditoriaUsuario{
		ChavePublica:  pubKey,
		SaldoAtual:    cadeia.ObterSaldo(pubKey),
		NonceAtual:    cadeia.ObterNonce(pubKey),
		Movimentacoes: make([]MovimentacaoSaldo, 0),
		Reputacao:     rep,
	}

	escrows := make(map[string]ledger.EstadoEscrow)
	for _, bloco := range cadeia.ObterBlocos() {
		for _, tx := range bloco.Transacoes {
			switch tx.Tipo {
			case ledger.TipoCredito:
				var p ledger.PayloadCredito
				if json.Unmarshal(tx.Payload, &p) == nil && p.Destino == pubKey {
					aud.Movimentacoes = append(aud.Movimentacoes, MovimentacaoSaldo{
						BlocoIndex:         bloco.Index,
						EmpresaPropositora: bloco.EmpresasID,
						TransacaoID:        tx.ID,
						Tipo:               string(tx.Tipo),
						ValorDelta:         p.Valor,
						Detalhe:            p.Motivo,
						Timestamp:          tx.Timestamp,
					})
				}

			case ledger.TipoSaque:
				var p ledger.PayloadSaque
				if json.Unmarshal(tx.Payload, &p) == nil && tx.Origem == pubKey {
					aud.Movimentacoes = append(aud.Movimentacoes, MovimentacaoSaldo{
						BlocoIndex:         bloco.Index,
						EmpresaPropositora: bloco.EmpresasID,
						TransacaoID:        tx.ID,
						Tipo:               string(tx.Tipo),
						ValorDelta:         -p.Valor,
						Detalhe:            p.Motivo,
						Timestamp:          tx.Timestamp,
					})
				}

			case ledger.TipoEscrowLock:
				var p ledger.PayloadEscrowLock
				if json.Unmarshal(tx.Payload, &p) == nil {
					escrows[p.ReservaID] = ledger.EstadoEscrow{
						ReservaID:        p.ReservaID,
						PassageiroPubKey: tx.Origem,
						ValorTotal:       p.ValorTotal,
						Trechos:          p.Trechos,
						InicioViagem:     p.InicioViagem,
						Status:           ledger.EscrowTravado,
					}
					if tx.Origem == pubKey {
						aud.Movimentacoes = append(aud.Movimentacoes, MovimentacaoSaldo{
							BlocoIndex:         bloco.Index,
							EmpresaPropositora: bloco.EmpresasID,
							TransacaoID:        tx.ID,
							Tipo:               string(tx.Tipo),
							ValorDelta:         -p.ValorTotal,
							ReservaID:          p.ReservaID,
							Detalhe:            "Créditos comprometidos em escrow",
							Timestamp:          tx.Timestamp,
						})
					}
				}

			case ledger.TipoEscrowRelease:
				var p ledger.PayloadEscrowRelease
				if json.Unmarshal(tx.Payload, &p) == nil {
					if esc, ok := escrows[p.ReservaID]; ok {
						for _, t := range esc.Trechos {
							if t.MotoristaPubKey == pubKey {
								aud.Movimentacoes = append(aud.Movimentacoes, MovimentacaoSaldo{
									BlocoIndex:         bloco.Index,
									EmpresaPropositora: bloco.EmpresasID,
									TransacaoID:        tx.ID,
									Tipo:               string(tx.Tipo),
									ValorDelta:         t.Valor,
									ReservaID:          p.ReservaID,
									Detalhe:            fmt.Sprintf("Repasse por trecho na empresa %s", t.EmpresaID),
									Timestamp:          tx.Timestamp,
								})
							}
						}
					}
				}

			case ledger.TipoCancelamento:
				var p ledger.PayloadCancelamento
				if json.Unmarshal(tx.Payload, &p) == nil {
					if esc, ok := escrows[p.ReservaID]; ok {
						ehMotorista := false
						for _, t := range esc.Trechos {
							if t.MotoristaPubKey == tx.Origem {
								ehMotorista = true
								break
							}
						}
						tempoRestante := esc.InicioViagem - tx.Timestamp
						if ehMotorista || tempoRestante >= ledger.PrazoCancelamentoGratuitoSegundos {
							if esc.PassageiroPubKey == pubKey {
								aud.Movimentacoes = append(aud.Movimentacoes, MovimentacaoSaldo{
									BlocoIndex:         bloco.Index,
									EmpresaPropositora: bloco.EmpresasID,
									TransacaoID:        tx.ID,
									Tipo:               string(tx.Tipo),
									ValorDelta:         esc.ValorTotal,
									ReservaID:          p.ReservaID,
									Detalhe:            "Reembolso integral de cancelamento",
									Timestamp:          tx.Timestamp,
								})
							}
						} else {
							retencaoTotal := (esc.ValorTotal * ledger.PercentualRetencaoTardio) / 100
							reembolso := esc.ValorTotal - retencaoTotal
							if esc.PassageiroPubKey == pubKey {
								aud.Movimentacoes = append(aud.Movimentacoes, MovimentacaoSaldo{
									BlocoIndex:         bloco.Index,
									EmpresaPropositora: bloco.EmpresasID,
									TransacaoID:        tx.ID,
									Tipo:               string(tx.Tipo),
									ValorDelta:         reembolso,
									ReservaID:          p.ReservaID,
									Detalhe:            "Reembolso de 80% (cancelamento tardio)",
									Timestamp:          tx.Timestamp,
								})
							}
							var distribuido int64
							for idx, t := range esc.Trechos {
								parte := (t.Valor * ledger.PercentualRetencaoTardio) / 100
								distribuido += parte
								if idx == len(esc.Trechos)-1 {
									// Resto de divisao inteira vai para Trechos[0] conforme regra da cadeia.
								}
								if t.MotoristaPubKey == pubKey && parte > 0 {
									aud.Movimentacoes = append(aud.Movimentacoes, MovimentacaoSaldo{
										BlocoIndex:         bloco.Index,
										EmpresaPropositora: bloco.EmpresasID,
										TransacaoID:        tx.ID,
										Tipo:               string(tx.Tipo),
										ValorDelta:         parte,
										ReservaID:          p.ReservaID,
										Detalhe:            "Compensação de 20% por cancelamento tardio",
										Timestamp:          tx.Timestamp,
									})
								}
							}
							if resto := retencaoTotal - distribuido; resto > 0 && len(esc.Trechos) > 0 && esc.Trechos[0].MotoristaPubKey == pubKey {
								aud.Movimentacoes = append(aud.Movimentacoes, MovimentacaoSaldo{
									BlocoIndex:         bloco.Index,
									EmpresaPropositora: bloco.EmpresasID,
									TransacaoID:        tx.ID,
									Tipo:               string(tx.Tipo),
									ValorDelta:         resto,
									ReservaID:          p.ReservaID,
									Detalhe:            "Ajuste de arredondamento da retenção",
									Timestamp:          tx.Timestamp,
								})
							}
						}
					}
				}
			}
		}
	}

	return aud, nil
}

func imprimirDiagnosticoRede(w io.Writer, rel RelatorioRede) {
	fmt.Fprintln(w, "\n=== Diagnóstico Independente dos Nós ===")
	for _, n := range rel.Nos {
		estado := "OFFLINE"
		if n.Online {
			if n.Integro {
				estado = "ÍNTEGRO"
			} else {
				estado = "ADULTERADO/INVÁLIDO"
			}
		}
		fmt.Fprintf(w, "- %s | %s | Blocos: %d | TXs: %d | Hash: %s",
			n.URL, estado, n.Altura, n.TotalTransacoes, abreviar(n.UltimoHash))
		if n.Erro != "" {
			fmt.Fprintf(w, " | Motivo: %s", n.Erro)
		}
		fmt.Fprintln(w)
	}
	if rel.FonteCanonica != "" {
		fmt.Fprintf(w, "Fonte íntegra selecionada para auditoria: %s\n", rel.FonteCanonica)
	}
}

func imprimirAuditoriaItinerario(w io.Writer, aud AuditoriaItinerario) {
	fmt.Fprintf(w, "\n=== Auditoria do Itinerário/Reserva %s ===\n", aud.ReservaID)
	if !aud.Encontrado {
		fmt.Fprintln(w, "Nenhum registro encontrado na blockchain para essa reserva.")
		return
	}
	if aud.Escrow.ReservaID != "" {
		fmt.Fprintf(w, "Status Escrow: %s | Valor Total: R$ %d,00 (%d reais)\n",
			aud.Escrow.Status, aud.Escrow.ValorTotal, aud.Escrow.ValorTotal)
		fmt.Fprintf(w, "Passageiro: %s\n", abreviar(aud.Escrow.PassageiroPubKey))
		for i, t := range aud.Escrow.Trechos {
			fmt.Fprintf(w, "  Trecho %d: Empresa=%s | Motorista=%s | Valor=R$ %d,00\n",
				i, t.EmpresaID, abreviar(t.MotoristaPubKey), t.Valor)
		}
	}
	fmt.Fprintln(w, "Eventos registrados na cadeia:")
	for _, ev := range aud.Eventos {
		fmt.Fprintf(w, "  [Bloco #%d | %s] %s (%s) -> %s\n",
			ev.BlocoIndex, ev.EmpresaPropositora, ev.Tipo, ev.TransacaoID, ev.Detalhes)
	}
}

func imprimirAuditoriaUsuario(w io.Writer, aud AuditoriaUsuario) {
	fmt.Fprintf(w, "\n=== Auditoria Pública do Usuário (%s) ===\n", abreviar(aud.ChavePublica))
	fmt.Fprintf(w, "Saldo Atual: R$ %d,00 (%d reais) | Nonce: %d\n",
		aud.SaldoAtual, aud.SaldoAtual, aud.NonceAtual)
	fmt.Fprintf(w, "Reputação: %d avaliações (média %.2f) | Ausências: %d | Cancel. Tardios: %d | Denúncias: %d\n",
		aud.Reputacao.TotalAvaliacoes, aud.Reputacao.MediaNotas,
		aud.Reputacao.TotalAusencias, aud.Reputacao.TotalCancelamentosTardios, aud.Reputacao.TotalDenuncias)
	fmt.Fprintln(w, "Movimentações financeiras:")
	for _, m := range aud.Movimentacoes {
		fmt.Fprintf(w, "  [Bloco #%d | %s] %s (%+d reais) | Reserva: %s | %s\n",
			m.BlocoIndex, m.EmpresaPropositora, m.Tipo, m.ValorDelta, m.ReservaID, m.Detalhe)
	}
	fmt.Fprintln(w, "Ocorrências de reputação:")
	for _, r := range aud.Reputacao.Registros {
		fmt.Fprintf(w, "  [Bloco #%d | %s] %s | Nota: %d | Reserva: %s | %s\n",
			r.BlocoIndex, r.EmpresaPropositora, r.Categoria, r.Nota, r.ReservaID, r.Comentario)
	}
}

func imprimirBlocos(w io.Writer, cadeia *ledger.Cadeia) {
	fmt.Fprintln(w, "\n=== Blocos Verificados da Cadeia ===")
	for _, b := range cadeia.ObterBlocos() {
		fmt.Fprintf(w, "Bloco #%d | Propositor: %s | TXs: %d | Hash: %s | HashAnt: %s\n",
			b.Index, b.EmpresasID, len(b.Transacoes), abreviar(b.Hash), abreviar(b.HashAnt))
	}
}

func abreviar(texto string) string {
	if len(texto) <= 16 {
		return texto
	}
	return texto[:8] + "..." + texto[len(texto)-8:]
}

func lerLinhaAuditor(leitor *bufio.Reader, saida io.Writer, pergunta string) string {
	fmt.Fprint(saida, pergunta)
	linha, err := leitor.ReadString('\n')
	if err != nil {
		return "0"
	}
	return strings.TrimSpace(linha)
}
