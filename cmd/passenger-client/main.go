package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"vaijunto/internal/clienttcp"
	"vaijunto/internal/protocol"
)

func main() {
	// O menu do passageiro reutiliza a conexão TCP aberta durante a sessão.
	leitor := bufio.NewReader(os.Stdin)

	cliente, err := clienttcp.Conectar()
	if err != nil {
		log.Fatalf("não foi possível conectar ao servidor: %v", err)
	}
	defer cliente.Fechar()

	if !autenticar(leitor, cliente, protocol.PerfilPassageiro) {
		return
	}

	executarMenuPassageiro(leitor, cliente)
}

func executarMenuPassageiro(leitor *bufio.Reader, cliente *clienttcp.Cliente) {
	for {
		fmt.Println("\nVaiJunto - Passageiro")
		fmt.Println("1 - Buscar itinerários")
		fmt.Println("2 - Consultar minhas reservas")
		fmt.Println("3 - Cancelar reserva")
		fmt.Println("4 - Consultar carteira e saldo")
		fmt.Println("5 - Depositar reais")
		fmt.Println("6 - Sacar reais")
		fmt.Println("7 - Confirmar conclusão da viagem (liberar pagamento)")
		fmt.Println("8 - Avaliar motorista / registrar denúncia ou ausência")
		fmt.Println("9 - Consultar reputação de usuário")
		fmt.Println("0 - Sair")

		opcao := lerTexto(leitor, "Escolha: ")
		switch opcao {
		case "1":
			buscarEReservar(leitor, cliente)
		case "2":
			consultarReservas(cliente)
		case "3":
			cancelarReserva(leitor, cliente)
		case "4":
			consultarCarteira(cliente)
		case "5":
			depositarTokens(leitor, cliente)
		case "6":
			sacarTokens(leitor, cliente)
		case "7":
			concluirViagem(leitor, cliente)
		case "8":
			registrarReputacao(leitor, cliente)
		case "9":
			consultarReputacao(leitor, cliente)
		case "0":
			fmt.Println("Até logo!")
			return
		default:
			fmt.Println("Opção inválida.")
		}
	}
}

func autenticar(leitor *bufio.Reader, cliente *clienttcp.Cliente, perfil string) bool {
	// Permite nova tentativa após credenciais inválidas sem encerrar o cliente.
	for {
		fmt.Println("\nAutenticação")
		fmt.Println("1 - Entrar")
		fmt.Println("2 - Cadastrar e entrar")
		fmt.Println("0 - Sair")

		opcao := lerTexto(leitor, "Escolha: ")
		if opcao == "0" {
			fmt.Println("Até logo!")
			return false
		}
		if opcao != "1" && opcao != "2" {
			fmt.Println("Opção inválida.")
			continue
		}

		usuarioID := lerTexto(leitor, "ID do usuário: ")
		senha := lerTexto(leitor, "Senha (mínimo de 4 caracteres): ")

		if opcao == "2" {
			resposta, err := cliente.RegistrarUsuario(usuarioID, senha, perfil)
			if err != nil {
				fmt.Println("Erro de comunicação ao cadastrar:", err)
				continue
			}
			if !resposta.Sucesso {
				fmt.Println("Cadastro recusado:", resposta.Mensagem)
				continue
			}
		}

		var sessao protocol.SessaoIniciada
		resposta, err := cliente.Enviar("iniciar_sessao", protocol.IniciarSessao{
			UsuarioID: usuarioID,
			Senha:     senha,
		}, &sessao)
		if err != nil {
			fmt.Println("Erro de comunicação ao entrar:", err)
			continue
		}
		if !resposta.Sucesso {
			fmt.Println("Autenticação recusada:", resposta.Mensagem)
			continue
		}

		fmt.Println("Sessão iniciada com sucesso.")
		if sessao.ChavePublica != "" {
			fmt.Printf("Chave pública: %s\n", abreviarChave(sessao.ChavePublica))
			fmt.Printf("Saldo atual: R$ %d,00 (%d reais)\n", sessao.Saldo, sessao.Saldo)
		}
		return true
	}
}

func buscarEReservar(leitor *bufio.Reader, cliente *clienttcp.Cliente) {
	// A busca mostra possibilidades, mas a vaga só é garantida na confirmação.
	origem := lerTexto(leitor, "Cidade de origem: ")
	destino := lerTexto(leitor, "Cidade de destino: ")
	dataDesejada := lerDataDesejada(leitor)
	quantidadeAssentos := lerInteiroPositivo(leitor, "Quantidade de assentos: ")

	dados := protocol.BuscarItinerarios{
		Origem:             origem,
		Destino:            destino,
		QuantidadeAssentos: quantidadeAssentos,
		DataDesejada:       dataDesejada,
	}

	var itinerarios []protocol.ItinerarioEncontrado
	resposta, err := cliente.Enviar("buscar_itinerarios", dados, &itinerarios)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}
	if !resposta.Sucesso {
		fmt.Println("Busca recusada:", resposta.Mensagem)
		return
	}

	if len(itinerarios) == 0 {
		fmt.Println("Nenhum itinerário encontrado.")
		return
	}

	mostrarItinerarios(itinerarios)

	for {
		escolha := lerInteiroNaoNegativo(
			leitor,
			"Digite o número da opção para reservar ou 0 para voltar: ",
		)
		if escolha == 0 {
			return
		}
		if escolha > len(itinerarios) {
			fmt.Println("Opção inexistente.")
			continue
		}

		// A opção exibida começa em 1 para o usuário, enquanto slices de Go começam
		// em zero; por isso escolha-1 seleciona a posição correta.
		itinerario := itinerarios[escolha-1]
		// A reserva envia a identidade de cada trecho escolhido, não apenas o
		// itinerário exibido; assim o servidor consegue revalidar as vagas.
		referencias := make([]protocol.ReferenciaTrecho, 0, len(itinerario.Trechos))
		for _, trecho := range itinerario.Trechos {
			referencias = append(referencias, protocol.ReferenciaTrecho{
				EmpresaID: trecho.EmpresaID,
				CaronaID:  trecho.CaronaID,
				Ordem:     trecho.Ordem,
			})
		}

		// O ID técnico é criado automaticamente para evitar colisões entre
		// reservas simultâneas. O passageiro o consulta antes de cancelar.
		confirmar := protocol.ConfirmarReserva{
			IDReserva:          novoIDReserva(),
			QuantidadeAssentos: quantidadeAssentos,
			Trechos:            referencias,
		}

		var reserva protocol.Reserva
		resposta, err = cliente.Enviar("confirmar_reserva", confirmar, &reserva)
		if err != nil {
			fmt.Println("Erro de comunicação:", err)
			return
		}
		if !resposta.Sucesso {
			fmt.Println("Reserva recusada:", resposta.Mensagem)
			return
		}

		fmt.Printf("Reserva %s confirmada para %d assento(s).\n", reserva.ID, reserva.QuantidadeAssentos)
		if reserva.StatusEscrow != "" {
			fmt.Printf("Pagamento em custódia (%s): R$ %d,%02d\n",
				reserva.StatusEscrow,
				reserva.ValorTotalCentavos/100,
				reserva.ValorTotalCentavos%100,
			)
		}
		return
	}
}

func consultarReservas(cliente *clienttcp.Cliente) {
	// A consulta é filtrada no servidor pelo usuário da sessão atual.
	var reservas []protocol.Reserva
	resposta, err := cliente.Enviar("consultar_reservas", struct{}{}, &reservas)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}
	if !resposta.Sucesso {
		fmt.Println("Consulta recusada:", resposta.Mensagem)
		return
	}

	if len(reservas) == 0 {
		fmt.Println("Você ainda não possui reservas.")
		return
	}

	for _, reserva := range reservas {
		infoEscrow := ""
		if reserva.StatusEscrow != "" {
			infoEscrow = fmt.Sprintf(" | Escrow: %s (R$ %d,%02d)",
				reserva.StatusEscrow,
				reserva.ValorTotalCentavos/100,
				reserva.ValorTotalCentavos%100,
			)
		}
		fmt.Printf(
			"\nReserva %s - %s - %d assento(s)%s\n",
			reserva.ID,
			reserva.Status,
			reserva.QuantidadeAssentos,
			infoEscrow,
		)
		for _, trecho := range reserva.Trechos {
			fmt.Printf("- [%s] Carona %s, trecho %d\n", trecho.EmpresaID, trecho.CaronaID, trecho.Ordem)
		}
	}
}

func cancelarReserva(leitor *bufio.Reader, cliente *clienttcp.Cliente) {
	// O servidor também confere a propriedade da reserva antes de cancelá-la.
	idReserva := lerTexto(leitor, "ID da reserva a cancelar: ")
	dados := protocol.CancelarReserva{IDReserva: idReserva}

	// Não há corpo específico na resposta de cancelamento, apenas sucesso/erro.
	resposta, err := cliente.Enviar("cancelar_reserva", dados, nil)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}

	fmt.Println(resposta.Mensagem)
}

func consultarCarteira(cliente *clienttcp.Cliente) {
	var carteira protocol.CarteiraUsuario
	resposta, err := cliente.Enviar("consultar_carteira", struct{}{}, &carteira)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}
	if !resposta.Sucesso {
		fmt.Println("Consulta de carteira recusada:", resposta.Mensagem)
		return
	}

	fmt.Printf("\nCarteira de %s\n", carteira.UsuarioID)
	fmt.Printf("Chave pública: %s\n", carteira.ChavePublica)
	fmt.Printf("Saldo disponível: R$ %d,00 (%d reais)\n", carteira.Saldo, carteira.Saldo)
	fmt.Printf("Nonce atual: %d\n", carteira.NonceAtual)
}

func depositarTokens(leitor *bufio.Reader, cliente *clienttcp.Cliente) {
	valor := lerValorEmReais(leitor, "Valor do depósito em reais (ex.: 50): ")
	motivo := lerTextoOpcional(leitor, "Motivo (opcional, Enter para 'deposito'): ")

	var carteira protocol.CarteiraUsuario
	resposta, err := cliente.Enviar("depositar_tokens", protocol.DepositarTokens{
		Valor:  valor,
		Motivo: motivo,
	}, &carteira)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}
	if !resposta.Sucesso {
		fmt.Println("Depósito recusado:", resposta.Mensagem)
		return
	}

	fmt.Println(resposta.Mensagem)
	fmt.Printf("Novo saldo: R$ %d,00 (%d reais)\n", carteira.Saldo, carteira.Saldo)
}

func sacarTokens(leitor *bufio.Reader, cliente *clienttcp.Cliente) {
	valor := lerValorEmReais(leitor, "Valor do saque em reais (ex.: 20): ")
	motivo := lerTextoOpcional(leitor, "Motivo (opcional, Enter para 'saque'): ")

	var carteira protocol.CarteiraUsuario
	resposta, err := cliente.Enviar("sacar_tokens", protocol.SacarTokens{
		Valor:  valor,
		Motivo: motivo,
	}, &carteira)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}
	if !resposta.Sucesso {
		fmt.Println("Saque recusado:", resposta.Mensagem)
		return
	}

	fmt.Println(resposta.Mensagem)
	fmt.Printf("Novo saldo: R$ %d,00 (%d reais)\n", carteira.Saldo, carteira.Saldo)
}

func lerValorEmReais(leitor *bufio.Reader, pergunta string) int64 {
	for {
		texto := strings.ReplaceAll(lerTexto(leitor, pergunta), ",", ".")
		partes := strings.Split(texto, ".")
		if len(partes) > 2 || partes[0] == "" {
			fmt.Println("Informe um valor válido em reais (ex.: 50 ou 50,00).")
			continue
		}
		if len(partes) == 2 && partes[1] != "0" && partes[1] != "00" {
			fmt.Println("O token da carteira opera em reais inteiros (ex.: 50 ou 50,00).")
			continue
		}
		valor, err := strconv.ParseInt(partes[0], 10, 64)
		if err != nil || valor <= 0 {
			fmt.Println("Digite um valor em reais maior que zero.")
			continue
		}
		return valor
	}
}

func concluirViagem(leitor *bufio.Reader, cliente *clienttcp.Cliente) {
	idReserva := lerTexto(leitor, "ID da reserva concluída para liberar pagamento: ")

	resposta, err := cliente.Enviar("concluir_viagem", protocol.ConcluirViagem{
		IDReserva: idReserva,
	}, nil)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}
	if !resposta.Sucesso {
		fmt.Println("Conclusão recusada:", resposta.Mensagem)
		return
	}

	fmt.Println(resposta.Mensagem)
}

func registrarReputacao(leitor *bufio.Reader, cliente *clienttcp.Cliente) {
	idReserva := lerTexto(leitor, "ID da reserva: ")
	fmt.Println("Tipo de registro: 1 - Avaliação (nota 1 a 5) | 2 - Ausência no embarque (NO_SHOW) | 3 - Denúncia")
	tipoOpcao := lerTexto(leitor, "Escolha o tipo: ")

	var categoria string
	var nota int
	switch tipoOpcao {
	case "1":
		categoria = "AVALIACAO"
		nota = lerInteiroIntervalo(leitor, "Nota (1 a 5): ", 1, 5)
	case "2":
		categoria = "NO_SHOW"
	case "3":
		categoria = "DENUNCIA"
	default:
		fmt.Println("Tipo inválido.")
		return
	}

	alvo := lerTextoOpcional(leitor, "ID ou chave pública do motorista (Enter se houver apenas 1 motorista na reserva): ")
	comentario := lerTextoOpcional(leitor, "Comentário/motivo: ")

	req := protocol.RegistrarReputacao{
		IDReserva:  idReserva,
		Categoria:  categoria,
		Nota:       nota,
		Comentario: comentario,
	}
	if len(alvo) == 64 {
		req.AlvoPubKey = alvo
	} else if alvo != "" {
		req.AlvoUsuarioID = alvo
	}

	resposta, err := cliente.Enviar("registrar_reputacao", req, nil)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}
	if !resposta.Sucesso {
		fmt.Println("Registro recusado:", resposta.Mensagem)
		return
	}

	fmt.Println(resposta.Mensagem)
}

func consultarReputacao(leitor *bufio.Reader, cliente *clienttcp.Cliente) {
	alvo := lerTextoOpcional(leitor, "ID ou chave pública do usuário (Enter para consultar sua própria reputação): ")
	req := protocol.ConsultarReputacao{}
	if len(alvo) == 64 {
		req.ChavePublica = alvo
	} else if alvo != "" {
		req.UsuarioID = alvo
	}

	var resumo protocol.ResumoReputacao
	resposta, err := cliente.Enviar("consultar_reputacao", req, &resumo)
	if err != nil {
		fmt.Println("Erro de comunicação:", err)
		return
	}
	if !resposta.Sucesso {
		fmt.Println("Consulta recusada:", resposta.Mensagem)
		return
	}

	fmt.Printf("\nReputação Pública (%s)\n", abreviarChave(resumo.ChavePublica))
	fmt.Printf("Avaliações: %d | Nota média: %.2f\n", resumo.TotalAvaliacoes, resumo.MediaNotas)
	fmt.Printf("Ausências (NO_SHOW): %d | Cancelamentos tardios: %d | Denúncias: %d\n",
		resumo.TotalAusencias, resumo.TotalCancelamentosTardios, resumo.TotalDenuncias)
	for _, r := range resumo.Registros {
		fmt.Printf("- [Bloco #%d por %s] %s | Reserva: %s | Nota: %d | %s\n",
			r.BlocoIndex, r.EmpresaPropositora, r.Categoria, r.ReservaID, r.Nota, r.Comentario)
	}
}

func mostrarItinerarios(itinerarios []protocol.ItinerarioEncontrado) {
	// Converte os valores internos em centavos para uma apresentação em reais.
	for indice, itinerario := range itinerarios {
		fmt.Printf("\nOpção %d - %s até %s\n", indice+1, itinerario.Origem, itinerario.Destino)
		fmt.Printf(
			"Preço total: R$ %d,%02d\n",
			itinerario.PrecoTotalCentavos/100,
			itinerario.PrecoTotalCentavos%100,
		)

		for _, trecho := range itinerario.Trechos {
			reputacaoTexto := "sem avaliações"
			if trecho.TotalAvaliacoes > 0 {
				reputacaoTexto = fmt.Sprintf("nota %.1f (%d aval.)", trecho.MediaNotaMotorista, trecho.TotalAvaliacoes)
			}
			motoristaTexto := trecho.MotoristaID
			if motoristaTexto == "" {
				motoristaTexto = abreviarChave(trecho.MotoristaPubKey)
			}
			fmt.Printf(
				"- [%s] %s → %s - %s até %s - R$ %d,%02d - %d vaga(s) - Motorista: %s (%s)\n",
				trecho.EmpresaID,
				trecho.Origem,
				trecho.Destino,
				formatarHorario(trecho.HorarioSaida),
				formatarHorario(trecho.HorarioChegada),
				trecho.PrecoCentavos/100,
				trecho.PrecoCentavos%100,
				trecho.AssentosDisponiveis,
				motoristaTexto,
				reputacaoTexto,
			)
		}
	}
}

func abreviarChave(chave string) string {
	if len(chave) <= 16 {
		return chave
	}
	return chave[:8] + "..." + chave[len(chave)-8:]
}

func lerDataDesejada(leitor *bufio.Reader) string {
	// O servidor recebe RFC3339, mas o terminal aceita um formato mais amigável.
	for {
		texto := lerTexto(leitor, "Data desejada para saída (dd/mm/aaaa): ")
		fusoBrasil := time.FixedZone("BRT", -3*60*60)
		data, err := time.ParseInLocation("02/01/2006", texto, fusoBrasil)
		if err != nil {
			fmt.Println("Data inválida; use dd/mm/aaaa.")
			continue
		}
		return data.Format(time.RFC3339)
	}
}

func formatarHorario(horarioRFC3339 string) string {
	// Faz o caminho inverso para apresentar no terminal uma data curta e legível.
	horario, err := time.Parse(time.RFC3339, horarioRFC3339)
	if err != nil {
		return horarioRFC3339
	}
	return horario.Format("02/01 15:04")
}

func novoIDReserva() string {
	// O gerador criptograficamente aleatório torna colisões extremamente improváveis.
	bytesAleatorios := make([]byte, 8)
	_, err := rand.Read(bytesAleatorios)
	if err == nil {
		return "reserva-" + hex.EncodeToString(bytesAleatorios)
	}

	return fmt.Sprintf("reserva-%d", time.Now().UnixNano())
}

func lerInteiroPositivo(leitor *bufio.Reader, pergunta string) int {
	// Reutiliza a leitura não negativa e restringe os campos que não aceitam zero.
	for {
		valor := lerInteiroNaoNegativo(leitor, pergunta)
		if valor > 0 {
			return valor
		}

		fmt.Println("Digite um número maior que zero.")
	}
}

func lerInteiroIntervalo(leitor *bufio.Reader, pergunta string, min, max int) int {
	for {
		valor := lerInteiroNaoNegativo(leitor, pergunta)
		if valor >= min && valor <= max {
			return valor
		}
		fmt.Printf("Digite um número entre %d e %d.\n", min, max)
	}
}

func lerInteiroNaoNegativo(leitor *bufio.Reader, pergunta string) int {
	for {
		texto := lerTexto(leitor, pergunta)
		valor, err := strconv.Atoi(texto)
		if err != nil || valor < 0 {
			fmt.Println("Digite um número inteiro não negativo.")
			continue
		}

		return valor
	}
}

func lerTexto(leitor *bufio.Reader, pergunta string) string {
	// Repetir a pergunta dá ao terminal uma validação simples de campos vazios.
	for {
		fmt.Print(pergunta)

		texto, err := leitor.ReadString('\n')
		if err != nil {
			log.Fatalf("não foi possível ler a entrada: %v", err)
		}

		texto = strings.TrimSpace(texto)
		if texto == "" {
			fmt.Println("Este campo não pode ficar vazio.")
			continue
		}

		return texto
	}
}

func lerTextoOpcional(leitor *bufio.Reader, pergunta string) string {
	fmt.Print(pergunta)
	texto, err := leitor.ReadString('\n')
	if err != nil {
		return ""
	}
	return strings.TrimSpace(texto)
}
