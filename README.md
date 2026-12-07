# VaiJunto — Problema 3: Consórcio de Caronas Descentralizado com Blockchain

Relatório técnico e documentação de produto da disciplina **TEC502 (Concorrência e Conectividade)** — Universidade Estadual de Feira de Santana (UEFS).  
**Autores:** Gabriel Oliveira de Freitas e Arthur de Andrade Souza

Evolução da arquitetura distribuída do Problema 2 para um sistema com **livro-razão distribuído (*blockchain* permissionada de consórcio)**, garantindo pagamentos atômicos multiempresa via *escrow*, emissão e posse criptográfica de créditos digitais (*tokens*), prevenção de gasto duplo, aplicação automática de regras de cancelamento na rede, reputação pública imutável vinculada ao usuário e auditoria independente sem servidor central.

---

## Sumário

1. [Contexto e Motivação](#1-contexto-e-motivação)
2. [Fundamentação Teórica: O que é Blockchain e Conceitos Adotados](#2-fundamentação-teórica-o-que-é-blockchain-e-conceitos-adotados)
3. [Arquitetura da Solução e Plataforma](#3-arquitetura-da-solução-e-plataforma)
4. [Estrutura Criptográfica e Diagramas (Inspirados no Artigo do Bitcoin)](#4-estrutura-criptográfica-e-diagramas-inspirados-no-artigo-do-bitcoin)
5. [Consenso, Disponibilidade e Tolerância a Adulterações](#5-consenso-disponibilidade-e-tolerância-a-adulterações)
6. [Moeda Digital, Gasto Duplo, Escrow Atômico e Cancelamentos](#6-moeda-digital-gasto-duplo-escrow-atômico-e-cancelamentos)
7. [Reputação Descentralizada e Identidade Criptográfica](#7-reputação-descentralizada-e-identidade-criptográfica)
8. [Auditoria Independente do Consórcio](#8-auditoria-independente-do-consórcio)
9. [Explicação Detalhada do Código e Estrutura de Diretórios](#9-explicação-detalhada-do-código-e-estrutura-de-diretórios)
10. [Manual de Execução, Testes e Roteiro de Arguição](#10-manual-de-execução-testes-e-roteiro-de-arguição)
11. [Referências Bibliográficas](#11-referências-bibliográficas)

---

### Rastreabilidade dos Itens do Barema

| # | Item do Barema | Seção do Relatório | Principais Arquivos no Código |
| :-: | :--- | :--- | :--- |
| 1 | **Arquitetura e Plataforma** | [Seções 2 e 3](#2-fundamentação-teórica-o-que-é-blockchain-e-conceitos-adotados) | `cmd/server/main.go`, `internal/consorcio/servidor.go` |
| 2 | **Consenso e Disponibilidade** | [Seção 5](#5-consenso-disponibilidade-e-tolerância-a-adulterações) | `internal/consorcio/consenso.go`, `consenso_test.go` |
| 3 | **Imutabilidade e Adulteração** | [Seções 4 e 5.2](#4-estrutura-criptográfica-e-diagramas-inspirados-no-artigo-do-bitcoin) | `internal/ledger/bloco.go`, `internal/consorcio/consenso.go` |
| 4 | **Moeda Digital e Gasto Duplo** | [Seção 6.1](#61-emissão-da-moeda-digital-token-e-prevenção-de-gasto-duplo) | `internal/ledger/transacao.go`, `internal/ledger/cadeia.go` |
| 5 | **Pagamento do Itinerário** | [Seção 6.2](#62-integração-2pc--blockchain-pagamento-atômico-do-itinerário) | `internal/consorcio/transacao.go`, `internal/ledger/cadeia.go` |
| 6 | **Regras de Cancelamento** | [Seção 6.3](#63-ciclo-de-vida-do-escrow-e-regras-de-cancelamento-pela-rede) | `internal/ledger/cadeia.go`, `cmd/server/main.go` |
| 7 | **Reputação** | [Seção 7.2](#72-registro-público-e-portátil-entre-empresas) | `internal/ledger/reputacao.go`, `reputacao_test.go` |
| 8 | **Identidade e Assinatura** | [Seções 4.1 e 7.1](#71-identidades-e-chaves-privadas) | `internal/ledger/assinatura.go`, `internal/auth/usuarios.go` |
| 9 | **Auditoria** | [Seção 8](#8-auditoria-independente-do-consórcio) | `cmd/auditor-client/main.go`, `main_test.go` |
| 10 | **Testes e Gráficos** | [Seções 9.2 e 10.4](#104-suíte-de-testes-automatizados--race) | `*_test.go` em todos os pacotes + `cmd/simulator/` |
| 11 | **Emulação (Docker e Lab)** | [Seções 10.1 a 10.5](#101-mapeamento-de-portas-e-volumes-1-máquina-local) | `Dockerfile`, `docker-compose.yml` |

---

## 1. Contexto e Motivação

Na versão anterior do sistema (Problema 2), as empresas do consórcio (**Empresa A**, **Empresa B** e **Empresa C**) já cooperavam para publicar trechos de carona e confirmar reservas multiempresa de forma atômica por meio de *Two-Phase Commit* (2PC). Contudo, dois problemas críticos de confiança surgiram com a operação financeira e a reputação:

1. **Divergência financeira e ausência de custódia confiável:** cada empresa registrava cobranças, cancelamentos e repasses em sua própria base isolada. Isso gerava conflitos de conciliação (trechos cobrados sem registro na empresa do motorista, divergências sobre prazo de cancelamento e repasses contestados), sem que nenhuma empresa aceitasse subordinar seu caixa a uma concorrente ou a um banco central.
2. **Reputação mutável e presa à empresa local:** avaliações, denúncias e ausências no embarque ficavam no banco privado da empresa de cadastro. Uma empresa podia ocultar notas negativas de seus motoristas, ou um motorista mal avaliado podia "apagar" seu passado migrando para outra empresa parceira.

Para resolver ambos os problemas sem introduzir nenhum ponto centralizado, o **VaiJunto** passa a operar sobre uma **Blockchain Permissionada de Consórcio** replicada entre os servidores das empresas, onde nenhuma operação financeira ou de reputação pertence a uma única empresa.

---

## 2. Fundamentação Teórica: O que é Blockchain e Conceitos Adotados

### 2.1 O que é uma Blockchain (DLT)?
Uma **Blockchain** é uma classe de **Livro-Razão Distribuído (*Distributed Ledger Technology — DLT*)** estruturada como uma lista encadeada e replicada de blocos de transações, onde cada novo bloco carrega o **resumo criptográfico (*hash*) do bloco imediatamente anterior** (Nakamoto, 2008; Antonopoulos, 2017). Essa ligação encadeada cria uma trilha cronológica verificável por qualquer participante: alterar um único bit de uma transação antiga muda o *hash* daquele bloco e invalida todos os blocos seguintes.

### 2.2 Características da Blockchain no VaiJunto
| Característica | Como se manifesta no sistema |
| :--- | :--- |
| **Descentralização** | Não existe servidor mestre nem banco de dados único. Cada empresa mantém uma cópia completa e validada do mesmo livro-razão (`dados/<empresa>_ledger.json`). |
| **Imutabilidade** | Cada bloco recebe um identificador SHA-256 calculado sobre índice, *timestamp*, `hash_ant`, lista de transações e empresa propositora (`Bloco.CalcularHash()`). Qualquer alteração posterior quebra a cadeia e é rejeitada automaticamente. |
| **Atribuição Criptográfica** | Todas as operações exigem assinatura digital **Ed25519** gerada com a chave privada do autor (`AssinarTransacao`) e verificada com sua chave pública (`VerificarTransacao`). |
| **Consenso Distribuído** | Novos blocos só passam a valer quando aprovados em duas fases pela maioria dos nós íntegros do consórcio (quórum `2/3`). |
| **Determinismo de Estado** | O saldo de qualquer usuário, o estado de qualquer reserva em *escrow* e a reputação são reconstruídos deterministicamente executando os blocos do Bloco 0 até o topo (`reconstruirEstado`). |
| **Auditabilidade Pública (no consórcio)** | Qualquer nó ou auditor externo autorizado a ler a API pública do consórcio consegue revalidar toda a cadeia do zero sem depender do servidor de uma empresa específica. |

### 2.3 Tipo de Rede: Blockchain Permissionada de Consórcio vs. Pública
Redes **públicas (*permissionless*)**, como Bitcoin e Ethereum *mainnet*, permitem que qualquer nó anônimo ingresse na rede e dependem de mecanismos custosos como *Proof of Work* (PoW) para resistir a ataques Sybil.  
No cenário do VaiJunto, os operadores da rede são empresas conhecidas e contratualmente integrantes de um consórcio fechado (**Empresa A**, **Empresa B** e **Empresa C**). Por isso, adotou-se uma **Blockchain Permissionada de Consórcio**:
- Os nós validadores são os servidores oficiais das empresas do consórcio (identificados por chaves Ed25519 próprias);
- Não há necessidade de mineração PoW nem gasto energético artificial, permitindo **finalidade imediata** por votação em quórum de maioria;
- Os clientes finais (motoristas e passageiros) não precisam executar nós completos, mas possuem **identidades criptográficas próprias (par de chaves Ed25519)** que garantem que nenhuma empresa possa falsificar transações em seu nome.

### 2.4 Justificativa da Plataforma Escolhida (Implementação Própria em Go Nativo)
Optou-se por uma **implementação própria em Go puro (`go 1.26.0`)** utilizando exclusivamente a biblioteca padrão da linguagem (`crypto/ed25519`, `crypto/sha256`, `encoding/json`, `net/http`, `sync`), em vez de acoplar frameworks externos pesados como *Hyperledger Fabric* ou *Ethereum/Geth*. Essa escolha traz três vantagens diretas para o consórcio:
1. **Integração nativa com o protocolo 2PC existente:** o bloqueio em *escrow* ocorre exatamente entre a Fase 1 (*Prepare*) e a Fase 2 (*Commit*) da reserva distribuída, evitando discrepância entre assentos físicos e saldo financeiro;
2. **Transparência e auditabilidade didática:** todo o ciclo criptográfico, máquina de estados, regras de cancelamento e protocolo de consenso ficam visíveis, comentados e testáveis com `go test -race ./...`;
3. **Leveza de implantação:** cada nó é compilado em um único binário estático Alpine Linux (~15 MB no Docker), facilitando a execução em máquinas distintas do laboratório.

---

## 3. Arquitetura da Solução e Plataforma

*(Atende ao Item 1 do Barema)*

A rede é composta por **3 servidores autônomos** (`empresa-a`, `empresa-b` e `empresa-c`), executados em contêineres isolados. Cada nó opera em arquitetura **Dual-Stack** (TCP `:3080` para seus clientes locais e HTTP REST `:3090` para comunicação interempresas, consenso e auditoria) mantendo três bases locais persistentes em `/app/dados/`:
- `<empresa>.json`: catálogo local de caronas e reservas daquela empresa;
- `<empresa>_usuarios.json`: credenciais locais (salt + SHA-256) e par de chaves Ed25519 dos usuários;
- `<empresa>_ledger.json`: cópia completa, replicada e verificada da blockchain do consórcio (além de `<empresa>_chaves.json` com o par de chaves da própria empresa).

```mermaid
flowchart LR
    subgraph MA["Empresa A (TCP :3081 / REST :3091)"]
        MA_CLI["Passageiro / Motorista"] -->|"TCP JSON\n(:3080)"| SA["Servidor Empresa A\n+ MotorConsenso"]
        SA --> LA[("Ledger Local A\n(Blocos 0..N)")]
    end

    subgraph MB["Empresa B (TCP :3082 / REST :3092)"]
        MB_CLI["Passageiro / Motorista"] -->|"TCP JSON\n(:3080)"| SB["Servidor Empresa B\n+ MotorConsenso"]
        SB --> LB[("Ledger Local B\n(Blocos 0..N)")]
    end

    subgraph MC["Empresa C (TCP :3083 / REST :3093)"]
        MC_CLI["Passageiro / Motorista"] -->|"TCP JSON\n(:3080)"| SC["Servidor Empresa C\n+ MotorConsenso"]
        SC --> LC[("Ledger Local C\n(Blocos 0..N)")]
    end

    SA <-->|"REST :3090\n(Busca, 2PC, Consenso e Sync)"| SB
    SB <-->|"REST :3090\n(Busca, 2PC, Consenso e Sync)"| SC
    SA <-->|"REST :3090\n(Busca, 2PC, Consenso e Sync)"| SC

    AUD["Auditor Independente\n(cmd/auditor-client)\nNão precisa ser cliente"] -->|"GET /api/v1/ledger/blocos"| SA
    AUD -->|"GET /api/v1/ledger/blocos"| SB
    AUD -->|"GET /api/v1/ledger/blocos"| SC
```

---

## 4. Estrutura Criptográfica e Diagramas (Inspirados no Artigo do Bitcoin)

*(Atende aos Itens 3 e 8 do Barema)*

No artigo original do Bitcoin (*"Bitcoin: A Peer-to-Peer Electronic Cash System"*, Satoshi Nakamoto, 2008), a autenticidade das moedas e a ordem imutável das transações apoiam-se em dois diagramas fundamentais: a **Cadeia de Assinaturas Digitais** (Figura 2) e o **Encadeamento de Blocos por Hash / Servidor de Timestamp** (Figura 3). Abaixo estão os diagramas equivalentes da arquitetura do VaiJunto:

### 4.1 Cadeia de Assinaturas Digitais por Transação (Similar à Fig. 2 de Nakamoto)
Em vez de encadear UTXOs anônimos, o VaiJunto utiliza o **modelo de contas identificadas por chave pública Ed25519 + Nonce sequencial**. Cada operação (crédito, bloqueio em *escrow*, liberação, cancelamento ou avaliação) é serializada de forma determinística (`DadosParaAssinar()`), assinada com a chave privada do autor e verificada pelos validadores com a chave pública (`Origem`):

```text
+-------------------------------------------------------------------------+
|                    Transação TX_n (ex.: ESCROW_LOCK)                    |
|  ID: "escrow-lock-res-1" | Tipo: "ESCROW_LOCK" | Nonce: 2 | TS: ...     |
|  Origem (Chave Pública do Passageiro) | Payload JSON compactado         |
+------------------------------------+------------------------------------+
                                     |
                                     v
                     DadosParaAssinar() + Chave Privada
                            (Assinatura Ed25519)
                                     |
                                     v
            [ Assinatura Hexadecimal anexada em tx.Assinatura ]
                                     |
         +---------------------------+---------------------------+
         |                                                       |
         v                                                       v
   Verificação nos Nós (VerificarTransacao)        Próxima TX do mesmo usuário
   ed25519.Verify(tx.Origem, dados, Assinatura)    Exige Nonce > ultimoNonce (N+1)
   + confere ID inédito + saldo/regras             Impede Replay Attack / Gasto Duplo
```

```mermaid
flowchart LR
    T1["TX #1 (Nonce 1)\nCREDITO: +5000 tokens\nAssinada c/ PrivKey(User)"] -->|"Atualiza Saldo + Nonce=1"| T2["TX #2 (Nonce 2)\nESCROW_LOCK: -4000 tokens\nAssinada c/ PrivKey(User)"]
    T2 -->|"Reserva Concluída (Nonce=3)"| T3["TX #3 (Nonce 3)\nESCROW_RELEASE\nPaga Motorista A (+1500) e B (+2500)"]
    T3 -->|"Prova de Participação"| T4["TX #4 (Nonce 4)\nAVALIACAO (Nota 5)\nAssinada c/ PrivKey(User)"]
```

### 4.2 Encadeamento Criptográfico de Blocos (Similar à Fig. 3 de Nakamoto)
Cada empresa propõe lotes de transações em blocos encadeados. Todos os nós compartilham exatamente o mesmo **Bloco Inicial (Bloco 0 / Gênese)** determinístico (`TimestampInicial = 1793923200`, `HashAnt = 0000...0000`), garantindo que as cadeias partam da mesma raiz:

```text
+--------------------------+      +--------------------------+      +--------------------------+
|         Bloco 0          |      |         Bloco 1          |      |         Bloco 2          |
|    (Bloco Inicial)       |      |  Propositor: empresa-a   |      |  Propositor: empresa-b   |
+--------------------------+      +--------------------------+      +--------------------------+
| Index: 0                 |      | Index: 1                 |      | Index: 2                 |
| Timestamp: 1793923200    |  +-->| HashAnt: <Hash Bloco 0>  |  +-->| HashAnt: <Hash Bloco 1>  |
| HashAnt: 0000...0000     |  |   | Transacoes: [CREDITO...] |  |   | Transacoes: [LOCK, ...]  |
| Transacoes: []           |  |   | Assinatura_Empresa       |  |   | Assinatura_Empresa       |
| Hash: SHA-256(conteúdo)  |--+   | Hash: SHA-256(conteúdo)  |--+   | Hash: SHA-256(conteúdo)  |
+--------------------------+      +--------------------------+      +--------------------------+
                                                                                 |
     Qualquer edição no Bloco 1 muda seu Hash -> quebra HashAnt do Bloco 2 ------+
```

---

## 5. Consenso, Disponibilidade e Tolerância a Adulterações

*(Atende aos Itens 2 e 3 do Barema)*

### 5.1 Mecanismo de Consenso em Duas Fases e Quórum de Maioria
O pacote `internal/consorcio/consenso.go` implementa o [`MotorConsenso`](internal/consorcio/consenso.go), que coordena a ordenação global de blocos em duas fases inspirado em protocolos de consenso permissionado por quórum de maioria simples:
- **Fórmula de Quórum:** `QuorumMinimo = (TotalNos / 2) + 1`.
- Com **3 empresas** (`empresa-a`, `empresa-b`, `empresa-c`), o quórum necessário é **2 de 3 nós**:
  - **Tolerância a falhas:** até **1 servidor pode cair** sem interromper as escritas na blockchain (os 2 nós ativos mantêm maioria `2/3`).
  - **Degradação segura (Modo Somente Leitura):** se **2 servidores caírem** e restar apenas **1 nó ativo**, não há maioria (`1 < 2`). O servidor restante bloqueia automaticamente qualquer operação de escrita retornando `ErrQuorumInsuficiente` (*"operando em modo somente leitura"*), evitando *split-brain*, enquanto consultas de saldo, blocos, reputação e buscas continuam funcionando.

```mermaid
sequenceDiagram
    participant C as Cliente / Coordenador
    participant A as Empresa A (Propositora)
    participant B as Empresa B (Parceira)
    participant D as Empresa C (Parceira)

    C->>A: SubmeterTransacoes(txs)
    Note over A: 1. Verifica integridade local<br/>2. Sincroniza se estiver atrás<br/>3. Cria Bloco + Assinatura_Empresa<br/>4. Valida bloco localmente (Prepare)

    par Fase 1 - Votação (Prepare)
        A->>B: POST /api/v1/ledger/propor (Bloco)
        A->>D: POST /api/v1/ledger/propor (Bloco)
    end

    Note over B,D: Cada nó verifica assinatura da empresa,<br/>Index, HashAnt, Hash SHA-256,<br/>assinaturas Ed25519 e saldos (ValidarPropostaBloco)

    B-->>A: 200 OK (Aprovado: true)
    D-->>A: Timeout / Offline (ou Aprovado)

    alt Votos >= QuorumMinimo (2 de 3)
        Note over A: Fase 2 - Efetivação (Commit)<br/>Grava localmente (AdicionarBloco)
        par Broadcast Commit
            A->>B: POST /api/v1/ledger/confirmar
            A->>D: POST /api/v1/ledger/confirmar (se online)
        end
        A-->>C: ResultadoConsenso (Bloco confirmado)
    else Votos < QuorumMinimo
        A->>B: POST /api/v1/ledger/abortar
        A-->>C: ErrQuorumInsuficiente (Modo Somente Leitura)
    end
```

### 5.2 Ressincronização Pós-Queda e Rejeição Automática de Histórico Adulterado
Quando um servidor volta após uma queda ou antes de propor um novo bloco, `SincronizarComRede` consulta `GET /api/v1/ledger/blocos` em todas as empresas parceiras:
1. Para cada cadeia recebida, o nó executa **`ValidarCadeiaCompleta`**:
   - Confere Bloco Inicial (Gênese), sequência de índices, `HashAnt` e `Hash` SHA-256 (`ledger.ValidarCadeia`);
   - Verifica a assinatura digital Ed25519 da empresa propositora de cada bloco (`Assinatura_Empresa`);
   - Reexecuta **todas as transações desde o Bloco 0** em uma máquina de estados isolada (`ledger.NovaCadeia("")` + `SubstituirCadeia`) para garantir assinaturas Ed25519 de usuários, nonces, saldos e regras de custódia.
2. **Qualquer cadeia adulterada é rejeitada automaticamente** e ignorada sem intervenção humana (mesmo que o nó fraudador tenha tentado aumentar o tamanho da cadeia ou forjar transações).
3. Entre as cadeias válidas, o nó escolhe a de **maior altura (mais blocos)** e, em caso de empate, a de **maior volume total de transações**, atualizando seu disco atomicamente.
4. Caso um arquivo local `<empresa>_ledger.json` tenha sido corrompido em disco enquanto o servidor estava desligado, o servidor detecta o erro criptográfico logo na inicialização (`cmd/server/main.go`), emite um alerta de integridade e ressincroniza a cadeia válida a partir dos nós honestos.

---

## 6. Moeda Digital, Gasto Duplo, Escrow Atômico e Cancelamentos

*(Atende aos Itens 4, 5 e 6 do Barema)*

### 6.1 Emissão da Moeda Digital (*Token*) e Prevenção de Gasto Duplo
- **Unidade monetária:** cada *token* representa **1 centavo de Real** (`100 tokens = R$ 1,00`), mantendo compatibilidade direta com os preços em `PrecoCentavos`.
- **Emissão como depósito assinado (`TipoCredito`):** passageiros podem emitir créditos em sua carteira via operação TCP `depositar_tokens` (equivalente a um depósito de saldo inicial/recarga). A transação é assinada com a chave privada Ed25519 do usuário e só entra no saldo após aprovação em bloco pelo consenso.
- **Modelo Baseado em Contas + Nonce contra Gasto Duplo:**
  - `Cadeia.Estado` mantém `Saldos[pubKey]`, `Nonces[pubKey]` e `TXsProcessadas[tx.ID]`;
  - Toda transação exige **ID inédito** (impede duplicação idêntica) e **`Nonce > ultimoNonce` da chave de origem** (impede *replay attack* e ordena sequencialmente os gastos daquela conta);
  - Como os blocos são validados e aplicados sequencialmente sobre `Cadeia`, duas transações tentando gastar o mesmo saldo simultaneamente não passam juntas na validação: a primeira reduz `Saldos[pubKey]`, e a segunda falha imediatamente com erro de saldo insuficiente ou nonce repetido.

### 6.2 Integração 2PC + Blockchain (Pagamento Atômico do Itinerário)
Um dos pontos mais sensíveis da arquitetura é garantir que **nenhum assento fique reservado sem pagamento, e nenhum token fique preso se faltar vaga em alguma empresa**. Por isso, a gravação de `ESCROW_LOCK` na blockchain acontece **exatamente depois da Fase 1 (*Prepare*) e antes da Fase 2 (*Commit*)** do 2PC em `CoordenadorTransacao.ReservarItinerarioComEscrow`:

```mermaid
sequenceDiagram
    participant P as Passageiro (TCP)
    participant Coord as Coordenadora (Empresa A)
    participant Part as Participante (Empresa B)
    participant Net as Blockchain (Consenso 2/3)

    P->>Coord: confirmar_reserva (Trechos A + B)

    rect rgb(235, 245, 255)
        Note over Coord,Part: Fase 1 - Prepare dos Assentos (2PC)
        Coord->>Coord: Trava vaga provisória em A (TTL)
        Coord->>Part: POST /api/v1/transacoes/preparar
        Part-->>Coord: 200 OK (vagas bloqueadas com TTL)
    end

    rect rgb(255, 248, 230)
        Note over Coord,Net: Etapa Blockchain (entre Prepare e Commit!)
        Coord->>Net: SubmeterTransacoes(ESCROW_LOCK assinada)
        alt Saldo insuficiente / Sem quorum / Falha na assinatura
            Net-->>Coord: Erro / Rejeição
            Coord->>Part: POST /api/v1/transacoes/{id}/cancelar (Rollback de vagas)
            Coord-->>P: Reserva recusada (assentos e saldo preservados)
        else Bloco aprovado e confirmado no Ledger
            Net-->>Coord: ESCROW_LOCK confirmado (Status: TRAVADO)
        end
    end

    rect rgb(235, 255, 238)
        Note over Coord,Part: Fase 2 - Commit dos Assentos (2PC)
        Coord->>Coord: ConfirmarTransacao em A
        Coord->>Part: POST /api/v1/transacoes/{id}/confirmar
        Coord-->>P: Reserva confirmada + Escrow TRAVADO
    end
```

### 6.3 Ciclo de Vida do Escrow e Regras de Cancelamento pela Rede
A própria máquina de estados determinística da blockchain (`internal/ledger/cadeia.go`) aplica as regras financeiras acordadas pelo consórcio, sem depender da empresa onde o pedido foi feito:

```mermaid
stateDiagram-v2
    [*] --> TRAVADO: ESCROW_LOCK\n(Debita saldo do passageiro)

    TRAVADO --> LIBERADO: ESCROW_RELEASE\n(Passageiro confirma viagem)\nCredita cada motorista por trecho\n(inclusive de empresas diferentes)

    TRAVADO --> CANCELADO: CANCELAMENTO pelo Motorista\nou Passageiro >= 2h antes\n(Reembolso 100% ao passageiro)

    TRAVADO --> CANCELADO: CANCELAMENTO pelo Passageiro\ncom < 2h para início\n(80% reembolso + 20% dividido\nproporcionalmente aos motoristas)

    LIBERADO --> [*]
    CANCELADO --> [*]
```

---

## 7. Reputação Descentralizada e Identidade Criptográfica

*(Atende aos Itens 7 e 8 do Barema)*

### 7.1 Identidades e Chaves Privadas
- Ao cadastrar um usuário (`registrar_usuario` em `internal/auth/usuarios.go`), a empresa gera seu par de chaves **Ed25519** (`ledger.GerarParChaves()`), armazenado na carteira local do usuário na empresa (`dados/<empresa>_usuarios.json`), sendo a **chave pública hexadecimal** a identidade global daquele usuário na blockchain.
- Como toda transação de valor ou reputação precisa ser assinada com a **chave privada do autor**, nenhum usuário ou empresa mal-intencionada consegue gastar créditos alheios, concluir viagem por outro passageiro ou forjar avaliações em nome de terceiros.

### 7.2 Registro Público e Portátil entre Empresas
O módulo [`internal/ledger/reputacao.go`](internal/ledger/reputacao.go) integra todos os eventos de reputação diretamente sobre a cadeia de blocos:
- **Categorias registradas:**
  - `AVALIACAO`: nota de 1 a 5 + comentário (só pode ser lançada após `ESCROW_RELEASE`, ou seja, viagem efetivamente concluída);
  - `NO_SHOW`: registro de ausência no embarque;
  - `DENUNCIA`: relato disciplinar com motivo obrigatório;
  - `CANCELAMENTO_TARDIO`: detectado automaticamente ao varrer os blocos cruzando `TipoCancelamento` com o `InicioViagem` do `TipoEscrowLock` (`InicioViagem - tx.Timestamp < 7200s`).
- **Prevenção de fraudes de reputação:**
  - `cadeia.go` garante que `Origem != Alvo` e que **autor e alvo participaram juntos da mesma `ReservaID`** (`passageiro <-> motorista` daquele itinerário);
  - [`ValidarAvaliacaoNaCadeia`](internal/ledger/reputacao.go) adiciona proteção contra **avaliação duplicada** do mesmo autor para o mesmo alvo na mesma reserva;
  - **Migração de empresa:** como os registros ficam ligados à chave pública do usuário nos blocos replicados de todo o consórcio (e **não** ao banco privado de uma empresa), nenhuma empresa consegue editar ou apagar notas negativas, e qualquer participante visualiza a nota média real do motorista durante a busca (`buscar_itinerarios`).

---

## 8. Auditoria Independente do Consórcio

*(Atende ao Item 9 do Barema)*

Qualquer integrante ou fiscalizador do consórcio pode auditar a rede **sem precisar de conta de cliente** utilizando o binário [`cmd/auditor-client`](cmd/auditor-client/main.go):
- O auditor conecta-se às rotas públicas `GET /api/v1/ledger/blocos` de todos os nós configurados (`VAIJUNTO_AUDITOR_NOS`);
- Em vez de confiar cegamente no resumo de um servidor, o próprio auditor **baixa a cadeia bruta de cada nó e reexecuta a validação completa localmente** (`ledger.ValidarCadeia` + `SubstituirCadeia`), apontando em tempo real quais servidores estão **ÍNTEGRO**, **OFFLINE** ou **ADULTERADO/INVÁLIDO**;
- A partir da cadeia verificada, permite consultar:
  1. **Histórico completo de um itinerário/reserva:** bloqueio em *escrow*, cada motorista beneficiado e sua empresa, liberação ou cancelamento e avaliações/denúncias vinculadas;
  2. **Saldo e extrato completo de um usuário:** créditos emitidos, valores travados, repasses recebidos como motorista e reembolsos/retenções;
  3. **Reputação pública:** todas as notas, ausências, cancelamentos tardios e denúncias, com identificação do bloco e da empresa propositora;
  4. **Inspeção bloco a bloco** desde o Bloco 0.

---

## 9. Explicação Detalhada do Código e Estrutura de Diretórios

### 9.1 Mapa dos Pacotes e Arquivos

| Pacote / Arquivo | Responsabilidade no Projeto |
| :--- | :--- |
| [`internal/ledger/assinatura.go`](internal/ledger/assinatura.go) | Geração de pares Ed25519, assinatura e verificação de bytes e transações. |
| [`internal/ledger/transacao.go`](internal/ledger/transacao.go) | Definição de `Transacao` e dos payloads (`PayloadCredito`, `PayloadEscrowLock`, `PayloadEscrowRelease`, `PayloadCancelamento`, `PayloadAvaliacao`) com compactação JSON determinística (`DadosParaAssinar`). |
| [`internal/ledger/bloco.go`](internal/ledger/bloco.go) | Estrutura `Bloco`, criação do Bloco Inicial determinístico (`NovoBlocoInicial`), cálculo SHA-256 (`CalcularHash`) e validação de encadeamento (`ValidarCadeia`). |
| [`internal/ledger/cadeia.go`](internal/ledger/cadeia.go) | Máquina de estados determinística (`Estado`: saldos, nonces, IDs processados e escrows), persistência JSON em disco, pre-validação (`ValidarPropostaBloco`) e adoção de cadeia mais longa (`SubstituirCadeia`). |
| [`internal/ledger/reputacao.go`](internal/ledger/reputacao.go) | Construção e validação anti-duplicidade de transações de reputação (`NovaTransacaoReputacao`, `ValidarAvaliacaoNaCadeia`) e extração/sumarização do histórico público direto dos blocos (`ConsultarReputacao`, `ConsultarReputacaoPorReserva`). |
| [`internal/consorcio/consenso.go`](internal/consorcio/consenso.go) | [`MotorConsenso`](internal/consorcio/consenso.go): votação de blocos em duas fases, cálculo de quórum de maioria, modo somente leitura (`ErrQuorumInsuficiente`), verificação local/remota anti-adulteração e ressincronização pós-queda (`SincronizarComRede`). |
| [`internal/consorcio/servidor.go`](internal/consorcio/servidor.go) | API REST das empresas: busca de trechos com chaves dos motoristas (`/api/v1/trechos`), 2PC (`/api/v1/transacoes/*`) e consenso/auditoria (`/api/v1/ledger/status`, `blocos`, `propor`, `confirmar`, `abortar`, `reputacao`). |
| [`internal/consorcio/transacao.go`](internal/consorcio/transacao.go) | Coordenador 2PC integrado à blockchain (`ReservarItinerarioComEscrow`), garantindo gravação de `ESCROW_LOCK` entre o *Prepare* e o *Commit* dos assentos. |
| [`internal/consorcio/cliente.go`](internal/consorcio/cliente.go) e [`dto.go`](internal/consorcio/dto.go) | Cliente HTTP tolerante a falhas de parceiros e DTOs para transporte de trechos (com `motorista_id` e `motorista_pub_key`) e transações. |
| [`internal/store/caronas.go`](internal/store/caronas.go) | Catálogo local com exclusão mútua granular (mutex por trecho), controle de *leases* (TTL) na Fase 1 do 2PC e persistência JSON. |
| [`internal/search/itinerarios.go`](internal/search/itinerarios.go) | Algoritmo DFS com *backtracking* combinando trechos locais e remotos respeitando conexão mínima de 30 minutos. |
| [`internal/domain/`](internal/domain/) | Entidades `Carona`, `Trecho`, `Reserva` e `Itinerario`. |
| [`internal/auth/usuarios.go`](internal/auth/usuarios.go) | Cadastro e autenticação local (salt + SHA-256) e geração/persistência do par de chaves Ed25519 de cada usuário. |
| [`internal/protocol/message.go`](internal/protocol/message.go) e [`internal/clienttcp/client.go`](internal/clienttcp/client.go) | Mensagens JSON estritas do protocolo TCP (`depositar_tokens`, `consultar_carteira`, `concluir_viagem`, `registrar_reputacao`, `consultar_reputacao`, `auditar_ledger`) e cliente TCP compartilhado. |
| [`internal/config/config.go`](internal/config/config.go) | Leitura e validação de `VAIJUNTO_EMPRESA_ID`, portas e lista de parceiros do consórcio. |
| [`cmd/server/main.go`](cmd/server/main.go) | Servidor Dual-Stack de cada empresa integrando catálogo, usuários, 2PC, consenso e blockchain, com recuperação automática caso o arquivo de ledger local tenha sido corrompido. |
| [`cmd/passenger-client/main.go`](cmd/passenger-client/main.go) | Terminal do passageiro: busca (exibindo nota média dos motoristas), reserva com *escrow*, carteira/depósito, conclusão de viagem, avaliações/denúncias e consulta de reputação. |
| [`cmd/driver-client/main.go`](cmd/driver-client/main.go) | Terminal do motorista: publicação, consulta e cancelamento de caronas, consulta de carteira/saldo e registro/consulta de reputação (avaliações, `NO_SHOW` e denúncias). |
| [`cmd/auditor-client/main.go`](cmd/auditor-client/main.go) | Ferramenta independente de auditoria (via menu interativo ou flags CLI `-resumo`, `-reserva`, `-chave`). |
| [`cmd/simulator/main.go`](cmd/simulator/main.go) | Simulador autônomo de carga concorrente integrando 2PC, consenso, *escrow*, conservação de tokens e recuperação pós-falha entre 3 empresas. |
| [`docs/Blockchain.md`](docs/Blockchain.md), [`docs/api_rest.md`](docs/api_rest.md) e [`docs/protocolo.md`](docs/protocolo.md) | Especificações técnicas completas da blockchain/consenso, contratos REST interempresas e protocolo TCP cliente-servidor. |

### 9.2 Gráficos de Funcionamento e Resultados do Simulador

Em execução real do simulador autônomo (`go run ./cmd/simulator -passageiros 30`), **30 passageiros concorrentes** (cada um com 2.500 tokens depositados em lote no Bloco 1, totalizando **75.000 tokens emitidos**) disputam simultaneamente as **5 vagas** de um itinerário multiempresa (`Cidade1 -> Cidade2` pela Empresa A por 1.000 tokens + `Cidade2 -> Cidade3` pela Empresa B por 1.500 tokens), concluem as viagens e avaliam o motorista:

```text
==================================================
RELATÓRIO DO SIMULADOR DE CARGA E BLOCKCHAIN (Problema 3)
==================================================
Passageiros Simultâneos: 30
Total de Reservas Tentadas: 30
Reservas Confirmadas (2PC + Escrow): 5
Reservas Abortadas / Sem Vagas: 25
Altura Final da Blockchain: 12 blocos
Repasse Motorista A (Empresa A): 5000 tokens (R$ 50,00)
Repasse Motorista B (Empresa B): 7500 tokens (R$ 75,00)
Conservação Exata de Tokens: true
Consistência das 3 Cadeias do Consórcio: true
Tempo de Execução: 413.65879ms
==================================================
```

#### Distribuição de Tokens após Conclusão das 5 Viagens (Conservação de 75.000 Tokens)
```mermaid
xychart-beta
    title "Conservacao Exata de 75000 Tokens na Blockchain"
    x-axis ["Emitido Total", "Saldo Passageiros", "Motorista A (Emp A)", "Motorista B (Emp B)"]
    y-axis "Tokens (centavos)" 0 --> 80000
    bar [75000, 62500, 5000, 7500]
```

#### Comportamento de Disponibilidade e Concorrência (30 Requisições Simultâneas vs. Quórum)
```mermaid
xychart-beta
    title "Resultado das 30 Disputas Concorrentes por 5 Vagas (2PC + Escrow)"
    x-axis ["Tentativas", "Confirmadas (Escrow+Release)", "Abortadas (Rollback 2PC)"]
    y-axis "Quantidade de Reservas" 0 --> 32
    bar [30, 5, 25]
```

| Cenário de Nós Ativos no Consórcio | Quórum Necessário | Operações de Leitura (Saldo, Blocos, Reputação) | Operações de Escrita (Depósito, Escrow, Avaliação) | Comportamento da Rede |
| :---: | :---: | :---: | :---: | :--- |
| **3 de 3 servidores ativos** | `2` | Permitidas | Permitidas (`3/3`) | Operação normal com replicação total em tempo real. |
| **2 de 3 servidores ativos (1 queda)** | `2` | Permitidas | Permitidas (`2/3`) | Tolerância a falha de 1 nó; quando o 3º retorna, ressincroniza pela cadeia íntegra de maior volume. |
| **1 de 3 servidores ativos (2 quedas)** | `2` | Permitidas | Bloqueadas (`ErrQuorumInsuficiente`) | **Modo somente leitura** para impedir *split-brain* e inconsistência financeira. |
| **1 nó adulterado + 2 íntegros** | `2` | Permitidas nos nós íntegros | Permitidas apenas entre os `2/3` íntegros | Propostas e cadeias do nó adulterado são rejeitadas automaticamente e apontadas pelo `auditor-client`. |

---

## 10. Manual de Execução, Testes e Roteiro de Arguição

*(Atende aos Itens 10 e 11 do Barema)*

### 10.1 Mapeamento de Portas e Volumes (1 Máquina Local)

| Empresa | Porta TCP (Clientes) | Porta REST (Consórcio / Auditor) | Volume Persistente |
| :--- | :--- | :--- | :--- |
| **empresa-a** | `3081:3080` | `3091:3090` | `dados-empresa-a` |
| **empresa-b** | `3082:3080` | `3092:3090` | `dados-empresa-b` |
| **empresa-c** | `3083:3080` | `3093:3090` | `dados-empresa-c` |

### 10.2 Executar com Docker Compose em 1 Máquina
Subir os 3 servidores do consórcio em segundo plano:
```bash
docker compose up -d --build
```

Executar os clientes e o auditor diretamente em contêineres Docker na mesma rede `consorcio-net`:
```bash
# Passageiro conectado à Empresa A (para conectar na B ou C, troque VAIJUNTO_SERVER):
docker compose run --rm passenger-client
docker compose run --rm -e VAIJUNTO_SERVER=empresa-b:3080 passenger-client

# Motorista conectado à Empresa A ou Empresa B:
docker compose run --rm driver-client
docker compose run --rm -e VAIJUNTO_SERVER=empresa-b:3080 driver-client

# Auditor Independente (não precisa de login; audita os 3 nós via REST):
docker compose run --rm auditor-client

# Auditoria rápida via flags de linha de comando:
docker compose run --rm auditor-client -resumo
docker compose run --rm auditor-client -reserva <ID_DA_RESERVA>
docker compose run --rm auditor-client -chave <CHAVE_PUBLICA_HEX>

# Simulador autônomo de carga concorrente com Blockchain:
docker compose run --rm simulator
go run ./cmd/simulator -passageiros 30
```

### 10.3 Executar em 3 Computadores Distintos no Laboratório (1 Empresa por Máquina)
Cada computador do laboratório (ex.: via acesso `ssh -p <porta> <usuario>@<ip>`) executa 1 nó da rede. Substitua `IP1`, `IP2` e `IP3` pelos IPs reais de cada máquina (`hostname -I`):

```bash
# Em cada máquina, construir a imagem:
docker build -t vaijunto-node .
```

**PC 1 (`IP1` — Empresa A):**
```bash
docker rm -f empresa-a
docker run -d --name empresa-a \
  -e VAIJUNTO_EMPRESA_ID=empresa-a \
  -e VAIJUNTO_TCP_LISTEN=:3080 \
  -e VAIJUNTO_REST_LISTEN=:3090 \
  -e VAIJUNTO_PARCEIROS="empresa-b=http://IP2:3090,empresa-c=http://IP3:3090" \
  -p 3080:3080 -p 3090:3090 \
  -v dados-empresa-a:/app/dados \
  vaijunto-node
```

**PC 2 (`IP2` — Empresa B):**
```bash
docker rm -f empresa-b
docker run -d --name empresa-b \
  -e VAIJUNTO_EMPRESA_ID=empresa-b \
  -e VAIJUNTO_TCP_LISTEN=:3080 \
  -e VAIJUNTO_REST_LISTEN=:3090 \
  -e VAIJUNTO_PARCEIROS="empresa-a=http://IP1:3090,empresa-c=http://IP3:3090" \
  -p 3080:3080 -p 3090:3090 \
  -v dados-empresa-b:/app/dados \
  vaijunto-node
```

**PC 3 (`IP3` — Empresa C):**
```bash
docker rm -f empresa-c
docker run -d --name empresa-c \
  -e VAIJUNTO_EMPRESA_ID=empresa-c \
  -e VAIJUNTO_TCP_LISTEN=:3080 \
  -e VAIJUNTO_REST_LISTEN=:3090 \
  -e VAIJUNTO_PARCEIROS="empresa-a=http://IP1:3090,empresa-b=http://IP2:3090" \
  -p 3080:3080 -p 3090:3090 \
  -v dados-empresa-c:/app/dados \
  vaijunto-node
```

Para rodar os clientes em qualquer um dos computadores apontando para os nós do laboratório:
```bash
# Passageiro ou Motorista:
docker run -it --rm -e VAIJUNTO_SERVER=IP1:3080 vaijunto-node /app/passenger-client
docker run -it --rm -e VAIJUNTO_SERVER=IP2:3080 vaijunto-node /app/driver-client

# Auditor Independente consultando os 3 computadores:
docker run -it --rm -e VAIJUNTO_AUDITOR_NOS="http://IP1:3090,http://IP2:3090,http://IP3:3090" vaijunto-node /app/auditor-client
```

### 10.4 Suíte de Testes Automatizados (`-race`)
Executar todos os testes unitários e de integração com detector de condições de corrida:
```bash
go test -v -race -count=1 ./...
go vet ./...
```

Cobertura dos principais cenários exigidos no barema:
- **Gasto duplo e replay (`internal/ledger/cadeia_test.go`):** `TestRejeitaReplaySaldoInsuficienteEAvaliacao`
- **Pagamento atômico multiempresa e cancelamentos 100% vs. 80%/20% (`internal/ledger/cadeia_test.go` e `cmd/server/main_test.go`):** `TestCreditoEEscrowReleaseMultiTrecho`, `TestCancelamentoGratuitoETardio`, `TestFluxoCompletoTCPComBlockchainEscrowEReputacao`, `TestCancelamentoTCPAplicaRegraNaBlockchain`
- **Consenso, falha de nós, modo somente leitura e ressincronização (`internal/consorcio/consenso_test.go`):** `TestConsenso3ServidoresEQuorum2De3`, `TestToleranciaAFalha1NoEModoSomenteLeituraCom1De3`, `TestSincronizacaoPosQuedaMaiorVolume`, `Test2PCComEscrowEntrePrepareECommitERollbackSeSemSaldo`
- **Adulteração de histórico e rejeição automática (`internal/ledger/bloco_test.go`, `internal/consorcio/consenso_test.go` e `cmd/auditor-client/main_test.go`):** `TestValidarCadeiaDetectaAdulteracao`, `TestRejeicaoAutomaticaDeHistoricoAdulterado`, `TestAuditarRedeDetectaNoAdulteradoENoOffline`
- **Reputação entre empresas e anti-duplicidade (`internal/ledger/reputacao_test.go`):** `TestConsultarReputacaoEHistoricoEntreEmpresas`, `TestValidarAvaliacaoNaCadeiaEBloqueioDuplicidade`, `TestCancelamentoTardioContabilizadoNaReputacao`
- **Simulação sob carga concorrente, conservação de tokens e recuperação (`cmd/simulator/main_test.go`):** `TestSimuladorComprovandoAusenciaDeOverbookingESaldoExato`, `TestSimuladorComInjecaoDeFalhasERecuperacaoBlockchain`

### 10.5 Roteiro para Simular Queda de Nó e Adulteração na Arguição
1. **Interrupção de 1 nó (continuidade com quórum 2/3):**
   ```bash
   docker stop empresa-c
   ```
   A rede continua operando normalmente (depósitos, reservas com *escrow*, conclusões e avaliações funcionam entre `empresa-a` e `empresa-b`). No `auditor-client`, `empresa-c` aparece como `OFFLINE`.
2. **Interrupção de 2 nós (modo somente leitura com 1/3):**
   ```bash
   docker stop empresa-b
   ```
   Consultas de carteira, blocos e reputação continuam respondendo em `empresa-a`, mas tentativas de depósito/reserva/conclusão são recusadas com *"rede sem quorum minimo para escrita: operando em modo somente leitura"*.
3. **Recuperação automática pós-queda:**
   ```bash
   docker start empresa-b empresa-c
   ```
   Ao subir, os nós consultam os parceiros e sincronizam automaticamente pela cadeia íntegra de maior volume.
4. **Simular adulteração do histórico de um nó (ao vivo e nos testes):**
   - **Adulteração em disco no contêiner:** alterando qualquer campo do arquivo `/app/dados/empresa-c_ledger.json` e reiniciando o nó, o próprio servidor detecta o *hash*/assinatura adulterada na inicialização (`ALERTA DE INTEGRIDADE: ledger local inválido ou adulterado`), rejeita o histórico corrompido e ressincroniza automaticamente pela cadeia íntegra de `empresa-a` e `empresa-b`:
     ```bash
     docker exec empresa-c sh -c "sed -i 's/deposito/fraude-adulterada/' /app/dados/empresa-c_ledger.json"
     docker restart empresa-c
     docker logs empresa-c
     ```
   - **Adulteração em rede/memória (rejeição pelos pares e pelo auditor):** os testes automatizados abaixo injetam adulteração direta nos blocos servidos por `empresa-c` via REST (`GET /api/v1/ledger/blocos` e `POST /api/v1/ledger/propor`) e comprovam que `empresa-a`/`empresa-b` bloqueiam propostas adulteradas e o `auditor-client` classifica o nó fraudador como `ADULTERADO/INVÁLIDO`:
     ```bash
     go test -v -run TestRejeicaoAutomaticaDeHistoricoAdulterado ./internal/consorcio
     go test -v -run TestAuditarRedeDetectaNoAdulteradoENoOffline ./cmd/auditor-client
     ```

---

## 11. Referências Bibliográficas

1. **NAKAMOTO, Satoshi.** *Bitcoin: A Peer-to-Peer Electronic Cash System.* 2008. Disponível em: https://bitcoin.org/bitcoin.pdf.
2. **CASTRO, Miguel; LISKOV, Barbara.** *Practical Byzantine Fault Tolerance.* Proceedings of the Third Symposium on Operating Systems Design and Implementation (OSDI), USENIX, 1999.
3. **ANTONOPOULOS, Andreas M.** *Mastering Bitcoin: Programming the Open Blockchain.* 2ª ed. Sebastopol, CA: O'Reilly Media, 2017.
4. **NARAYANAN, Arvind; BONNEAU, Joseph; FELTEN, Edward; MILLER, Andrew; GOLDFEDER, Steven.** *Bitcoin and Cryptocurrency Technologies: A Comprehensive Introduction.* Princeton, NJ: Princeton University Press, 2016.
5. **COULOURIS, George; DOLLIMORE, Jean; KINDBERG, Tim; BLAIR, Gordon.** *Sistemas Distribuídos: Conceitos e Projeto.* 5ª ed. Porto Alegre: Bookman, 2013.
6. **TANENBAUM, Andrew S.; VAN STEEN, Maarten.** *Sistemas Distribuídos: Princípios e Paradigmas.* 2ª ed. São Paulo: Pearson Prentice Hall, 2007.
7. **JOSEFSSON, Simon; LIUSVAARA, Ilari.** *Edwards-Curve Digital Signature Algorithm (EdDSA) — RFC 8032.* Internet Engineering Task Force (IETF), 2017.
