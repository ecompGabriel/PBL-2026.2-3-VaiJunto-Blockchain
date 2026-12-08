# Especificação Técnica e Guia Visual da Blockchain — Consórcio VaiJunto (Problema 3)

Este documento detalha o funcionamento interno do livro-razão distribuído (*blockchain* permissionada de consórcio) implementado em [`vaijunto/internal/ledger`](../internal/ledger), sua integração ao consenso e ao 2PC em [`vaijunto/internal/consorcio`](../internal/consorcio) e a auditoria independente em [`cmd/auditor-client`](../cmd/auditor-client/main.go), reunindo grafos, diagramas de sequência, máquinas de estados e gráficos para apresentação.

---

## Sumário

1. [Modelo de Rede, Arquitetura e Topologia](#1-modelo-de-rede-arquitetura-e-topologia)
2. [Estrutura do Bloco, Encadeamento Criptográfico e Efeito da Adulteração](#2-estrutura-do-bloco-encadeamento-criptográfico-e-efeito-da-adulteração)
3. [Transações, Payloads e Cadeia de Assinaturas Ed25519](#3-transações-payloads-e-cadeia-de-assinaturas-ed25519)
4. [Máquina de Estados: Gasto Duplo, Escrow, Cancelamentos e Reputação Portátil](#4-máquina-de-estados-gasto-duplo-escrow-cancelamentos-e-reputação-portátil)
5. [Consenso em Duas Fases, Integração 2PC + Escrow e Ressincronização](#5-consenso-em-duas-fases-integração-2pc--escrow-e-ressincronização)
6. [Auditoria Independente do Consórcio](#6-auditoria-independente-do-consórcio)
7. [Gráficos de Desempenho, Conservação de Reais e Roteiro de Demonstração](#7-gráficos-de-desempenho-conservação-de-reais-e-roteiro-de-demonstração)

---

## 1. Modelo de Rede, Arquitetura e Topologia

- **Rede Permissionada de Consórcio:** operada pelos **3 nós servidores** das empresas participantes (`empresa-a`, `empresa-b`, `empresa-c`).
- **Sem Servidor Central e sem PoW:** como as empresas participantes são conhecidas, a rede utiliza quórum de maioria simples entre nós validadores autenticados por **Ed25519**, dispensando mineração computacional (*Proof of Work*) e permitindo confirmação determinística imediata.
- **Identidade Portátil do Usuário:** cada motorista e passageiro recebe um par de chaves **Ed25519** no cadastro ([`internal/auth/usuarios.go`](../internal/auth/usuarios.go)). Sua **chave pública hexadecimal** (32 bytes / 64 caracteres hex) é sua identidade global no livro-razão, desacoplada do servidor de origem.
- **Unidade Monetária (Token = Reais):** `1 real = R$ 1,00` (ex.: `25 reais = R$ 25,00`; suporta depósito via `CREDITO` e saque via `SAQUE`).

### 1.1 Grafo de Topologia da Rede Dual-Stack

```mermaid
flowchart LR
    subgraph PCA["PC 1 / Container: empresa-a (172.16.201.14)"]
        CLI_A["Passageiro / Motorista"] -->|"TCP :3080"| SRV_A["Servidor A + MotorConsenso"]
        SRV_A --> DB_A[("empresa-a_ledger.json\nBlocos 0..N")]
    end

    subgraph PCB["PC 2 / Container: empresa-b (172.16.201.16)"]
        CLI_B["Passageiro / Motorista"] -->|"TCP :3080"| SRV_B["Servidor B + MotorConsenso"]
        SRV_B --> DB_B[("empresa-b_ledger.json\nBlocos 0..N")]
    end

    subgraph PCC["PC 3 / Container: empresa-c (172.16.201.13)"]
        CLI_C["Passageiro / Motorista"] -->|"TCP :3080"| SRV_C["Servidor C + MotorConsenso"]
        SRV_C --> DB_C[("empresa-c_ledger.json\nBlocos 0..N")]
    end

    SRV_A <-->|"HTTP REST :3090\n(2PC + Consenso + Sync)"| SRV_B
    SRV_B <-->|"HTTP REST :3090\n(2PC + Consenso + Sync)"| SRV_C
    SRV_A <-->|"HTTP REST :3090\n(2PC + Consenso + Sync)"| SRV_C

    AUD["Auditor Independente\n(cmd/auditor-client · Sem Login)"] -->|"GET /api/v1/ledger/blocos"| SRV_A
    AUD -->|"GET /api/v1/ledger/blocos"| SRV_B
    AUD -->|"GET /api/v1/ledger/blocos"| SRV_C
```

---

## 2. Estrutura do Bloco, Encadeamento Criptográfico e Efeito da Adulteração

Cada bloco armazena um lote ordenado de transações e referencia o *hash* do bloco anterior ([`internal/ledger/bloco.go`](../internal/ledger/bloco.go)).

### 2.1 Bloco Inicial (Bloco 0) Determinístico
Todos os nós inicializam a cadeia com o **mesmo Bloco 0** via `NovoBlocoInicial()`, garantindo uma raiz idêntica no consórcio:

| Campo | Valor Fixo no Bloco 0 |
| :--- | :--- |
| `index` | `0` |
| `timestamp` | `1793923200` |
| `hash_ant` | `"0000000000000000000000000000000000000000000000000000000000000000"` (64 zeros) |
| `transacoes` | `[]` (lista vazia) |
| `empresas_id` | `"consorcio-inicial"` |
| `hash` | `SHA-256` determinístico dos campos acima |

### 2.2 Grafo de Encadeamento de Blocos e Cascata de Adulteração (Similar à Fig. 3 do Bitcoin)

```mermaid
flowchart LR
    B0["Bloco 0 (Gênese)\nIndex: 0 | TS: 1793923200\nHashAnt: 0000...0000\nHash: H0 = SHA-256(...)"] -->|"HashAnt = H0"| B1["Bloco 1 (empresa-a)\nIndex: 1 | TXs: [CREDITO, LOCK]\nAssinatura_Empresa: Ed25519(H1)\nHash: H1 = SHA-256(...)"]
    B1 -->|"HashAnt = H1"| B2["Bloco 2 (empresa-b)\nIndex: 2 | TXs: [RELEASE, AVAL]\nAssinatura_Empresa: Ed25519(H2)\nHash: H2 = SHA-256(...)"]

    ATK["Tentativa de Adulteração\nAltera 1 byte no Bloco 1"] -.->|"Muda H1 -> H1_falso"| B1
    B1 -.->|"HashAnt de B2 != H1_falso\n(Quebra Encadeamento)"| B2
```

### 2.3 Formato JSON do Bloco
```json
{
  "index": 1,
  "timestamp": 1796512000,
  "hash_ant": "e3b0c44298fc1c149afbf4c8996fb924...",
  "transacoes": [ ... ],
  "empresas_id": "empresa-a",
  "assinatura_empresa": "8f2a9c...",
  "hash": "4d91a03e7c2b..."
}
```

### 2.4 Fórmula do Hash (`CalcularHash`) e Validação Estrutural (`ValidarCadeia`)
O cálculo do *hash* utiliza **SHA-256** sobre a concatenação canônica delimitada por `|`:

```text
conteudo = fmt.Sprintf("%d|%d|%s|%s|%s",
    b.Index,
    b.Timestamp,
    b.HashAnt,
    string(json.Marshal(b.Transacoes)),
    b.EmpresasID,
)
b.Hash = hex(SHA256(conteudo))
```

Como `assinatura_empresa` fica fora da fórmula de `CalcularHash()`, o nó propositor calcula `b.Hash` primeiro e assina exatamente os bytes desse *hash* com sua chave privada Ed25519 antes de enviar o bloco para votação.

Uma cadeia `[]Bloco` só é considerada estruturalmente válida em `ValidarCadeia` se:
1. Não estiver vazia e `cadeia[0].Hash == NovoBlocoInicial().Hash`;
2. Para todo bloco `i >= 1`: `cadeia[i].Index == cadeia[i-1].Index + 1`;
3. `cadeia[i].HashAnt == cadeia[i-1].Hash`;
4. `cadeia[i].Hash == cadeia[i].CalcularHash()`.

---

## 3. Transações, Payloads e Cadeia de Assinaturas Ed25519

### 3.1 Envelope Comum e Grafo da Cadeia de Assinaturas (Similar à Fig. 2 do Bitcoin)
Em vez de encadear UTXOs anônimos, o VaiJunto vincula cada conta à sua **chave pública Ed25519** e exige **Nonce estritamente crescente** por emissor:

```mermaid
flowchart LR
    T1["TX #1 (Nonce 1)\nCREDITO: +50 reais\nAssinada c/ PrivKey(Pass)"] -->|"Saldo: R$ 50 | Nonce: 1"| T2["TX #2 (Nonce 2)\nESCROW_LOCK: -40 reais\nAssinada c/ PrivKey(Pass)"]
    T2 -->|"Saldo: R$ 10 | Nonce: 2"| T3["TX #3 (Nonce 3)\nESCROW_RELEASE\nMot A +15 reais | Mot B +25 reais"]
    T3 -->|"Prova de Viagem | Nonce: 3"| T4["TX #4 (Nonce 4)\nAVALIACAO (Nota 5)\nAssinada c/ PrivKey(Pass)"]
    T3 -->|"Resgate do Motorista"| T5["TX Motorista A (Nonce 1)\nSAQUE: -5 reais (Saldo R$ 10)\nAssinada c/ PrivKey(MotA)"]
```

```json
{
  "id": "escrow-lock-res-101",
  "tipo": "ESCROW_LOCK",
  "origem": "<chave_publica_ed25519_hex>",
  "nonce": 2,
  "timestamp": 1796512050,
  "payload": { ... },
  "assinatura": "<assinatura_ed25519_hex>"
}
```

### 3.2 Serialização Determinística para Assinatura (`DadosParaAssinar`)
Para impedir que diferenças de espaços ou indentação JSON quebrem a verificação criptográfica entre máquinas distintas, o `Payload` é compactado via `json.Compact` antes de gerar o vetor de bytes assinado:

```text
dados = "%s|%s|%s|%d|%d|%s" % (ID, Tipo, Origem, Nonce, Timestamp, payloadCompacto)
assinatura = hex(ed25519.Sign(chavePrivada, dados))
```

A validação `VerificarTransacao(tx)` executa `ed25519.Verify(chavePublicaOrigem, dados, assinatura)`, garantindo autenticidade e não repúdio ([`internal/ledger/assinatura.go`](../internal/ledger/assinatura.go)).

### 3.3 Os 6 Tipos de Transação

| `tipo` | Estrutura de `payload` | Regras Aplicadas na Rede (`cadeia.go`) |
| :--- | :--- | :--- |
| `CREDITO` | `{ "destino", "valor", "motivo" }` | Exige `destino != ""` e `valor > 0`. Soma `valor` (em reais) ao saldo da conta destino. |
| `SAQUE` | `{ "origem", "valor", "motivo" }` | Exige `valor > 0`, `Origem == tx.Origem` e `Saldos[Origem] >= valor`. Debita `valor` em reais da carteira do titular. |
| `ESCROW_LOCK` | `{ "reserva_id", "valor_total", "trechos": [{ "motorista_pub_key", "empresa_id", "valor" }], "inicio_viagem" }` | Exige `reserva_id` inédito, soma exata dos trechos igual a `valor_total` e `Saldos[Origem] >= valor_total`. Debita o passageiro e cria o escrow `TRAVADO`. |
| `ESCROW_RELEASE` | `{ "reserva_id" }` | Exige `Origem == PassageiroPubKey` e status `TRAVADO`. Credita todos os motoristas de todos os trechos atomicamente e muda status para `LIBERADO`. |
| `CANCELAMENTO` | `{ "reserva_id", "motivo" }` | Aceita apenas do passageiro ou de motorista participante, com status `TRAVADO`. Se motorista cancelar ou faltar `>= 7200s` (2h) para `inicio_viagem`, reembolsa **100%** ao passageiro; caso contrário, devolve **80%** ao passageiro e reparte **20%** proporcionalmente entre os motoristas (com resto inteiro em `Trechos[0]` para conservação exata de reais). |
| `AVALIACAO` | `{ "alvo", "reserva_id", "categoria", "nota", "comentario" }` | `categoria` em `{"AVALIACAO", "NO_SHOW", "DENUNCIA"}`. Exige `Origem != Alvo`, participação real de ambos na `reserva_id` (`passageiro <-> motorista`), nota `1..5` e status `LIBERADO` quando `categoria == "AVALIACAO"`. |

---

## 4. Máquina de Estados: Gasto Duplo, Escrow, Cancelamentos e Reputação Portátil

### 4.1 Modelo Baseado em Contas + Nonce ([`internal/ledger/cadeia.go`](../internal/ledger/cadeia.go))
O estado derivado (`Estado`) mantém quatro estruturas determinísticas reconstruídas do zero a partir dos blocos (`reconstruirEstado`):
- `Saldos map[string]int64`
- `Nonces map[string]uint64`
- `TXsProcessadas map[string]bool`
- `Escrows map[string]*EstadoEscrow`

**Prevenção contra Gasto Duplo e Replay Attack:**
1. **`TXsProcessadas[tx.ID]`:** rejeita qualquer transação com ID já processado;
2. **`tx.Nonce > estado.Nonces[tx.Origem]`:** exige ordem estritamente crescente por conta emissora;
3. **Execução atômica por bloco (`validarBlocoSemTrava` + `clonarEstado`):** toda transação do bloco candidato é simulada em uma cópia isolada do estado antes de efetivar qualquer alteração em `Cadeia.Blocos` ou no arquivo JSON em disco.

### 4.2 Diagrama de Estados do Escrow e Regras de Cancelamento

```mermaid
stateDiagram-v2
    [*] --> TRAVADO: ESCROW_LOCK\nDebita ValorTotal em reais do passageiro\nRegistra trechos e InicioViagem

    TRAVADO --> LIBERADO: ESCROW_RELEASE\nPassageiro confirma conclusao\nCredita motoristas por trecho (multi-empresa)

    TRAVADO --> CANCELADO: CANCELAMENTO pelo Motorista\nou Passageiro com >= 2h (7200s)\nReembolso 100% ao passageiro

    TRAVADO --> CANCELADO: CANCELAMENTO pelo Passageiro\ncom < 2h para inicio da viagem\n80% passageiro + 20% motoristas + CANCELAMENTO_TARDIO

    LIBERADO --> [*]
    CANCELADO --> [*]
```

### 4.3 Grafo de Portabilidade da Reputação entre Empresas ([`internal/ledger/reputacao.go`](../internal/ledger/reputacao.go))

```mermaid
flowchart TD
    USR["Identidade Global do Usuario\nChave Publica Ed25519 (AlvoPubKey)"]

    V1["Viagem 1 pela empresa-a\nBloco #2 -> AVALIACAO (Nota 5)"] --> USR
    V2["Viagem 2 apos migrar para empresa-b\nBloco #5 -> AVALIACAO (Nota 3) + DENUNCIA"] --> USR
    V3["Cancelamento < 2h\nBloco #7 -> CANCELAMENTO_TARDIO"] --> USR

    USR --> CONS["ConsultarReputacao(cadeia, AlvoPubKey)\nMedia: 4.00 | 2 Aval. | 1 Denuncia | 1 Canc. Tardio"]
    CONS --> BUSCA["Exibido para passageiros na busca\nMesmo trocando de empresa, nada se apaga"]
```

- **`NovaTransacaoReputacao`:** valida categoria, nota (`1..5` para `AVALIACAO`, `0` para `NO_SHOW` e `DENUNCIA`), obrigatoriedade de comentário em denúncias e assina a `Transacao` com a chave privada do autor;
- **`ValidarAvaliacaoNaCadeia`:** executa `Cadeia.ValidarTransacao(tx)` e verifica com `VerificarAvaliacaoDuplicada` se o autor já avaliou aquele alvo na mesma reserva;
- **`ExtrairRegistrosReputacao` / `ConsultarReputacao`:** percorre todos os blocos extraindo `AVALIACAO`, `NO_SHOW`, `DENUNCIA` e identificando automaticamente **`CANCELAMENTO_TARDIO`**.

---

## 5. Consenso em Duas Fases, Integração 2PC + Escrow e Ressincronização

### 5.1 Fluxo de Votação de Blocos em Duas Fases ([`internal/consorcio/consenso.go`](../internal/consorcio/consenso.go))

```mermaid
sequenceDiagram
    participant C as Cliente / Coordenador
    participant A as Empresa A (Propositora)
    participant B as Empresa B (Parceira)
    participant D as Empresa C (Parceira)

    C->>A: SubmeterTransacoes(txs)
    Note over A: Verifica integridade local e sincroniza atrasos\nCria Bloco + Assinatura_Empresa Ed25519\nValidarPropostaBloco (Prepare local)

    par Fase 1 - Votacao (Prepare)
        A->>B: POST /api/v1/ledger/propor (Bloco)
        A->>D: POST /api/v1/ledger/propor (Bloco)
    end

    Note over B,D: Cada no valida Assinatura_Empresa,\nIndex, HashAnt, SHA-256, Ed25519 e saldos

    B-->>A: 200 OK (Aprovado: true)
    D-->>A: Offline ou Aprovado

    alt Votos >= QuorumMinimo (2 de 3)
        Note over A: Fase 2 - Efetivacao (Commit)\nAplica localmente via AdicionarBloco
        par Broadcast Commit
            A->>B: POST /api/v1/ledger/confirmar
            A->>D: POST /api/v1/ledger/confirmar (se online)
        end
        A-->>C: ResultadoConsenso (Bloco confirmado)
    else Votos < QuorumMinimo (1 de 3)
        A->>B: POST /api/v1/ledger/abortar
        A-->>C: ErrQuorumInsuficiente (Modo Somente Leitura)
    end
```

### 5.2 Integração Atômica 2PC + Escrow ([`internal/consorcio/transacao.go`](../internal/consorcio/transacao.go))

```mermaid
sequenceDiagram
    participant P as Passageiro (TCP)
    participant Coord as Coordenadora (Empresa A)
    participant Part as Participante (Empresa B)
    participant Net as Blockchain (Quorum 2/3)

    P->>Coord: confirmar_reserva (Trechos A + B)

    rect rgb(235, 245, 255)
        Note over Coord,Part: Fase 1 - Prepare dos Assentos (2PC)
        Coord->>Coord: PrepararReserva local (TTL + ordenacao)
        Coord->>Part: POST /api/v1/transacoes/preparar
        Part-->>Coord: 200 OK (vagas travadas temporariamente)
    end

    rect rgb(255, 248, 230)
        Note over Coord,Net: Etapa Blockchain (entre Prepare e Commit)
        Coord->>Net: SubmeterTransacoes(ESCROW_LOCK assinada)
        alt Saldo insuficiente / Sem quorum / Falha na assinatura
            Net-->>Coord: Erro / Rejeicao
            Coord->>Part: POST /api/v1/transacoes/{id}/cancelar (Rollback de vagas)
            Coord-->>P: Reserva abortada (assentos e saldo preservados)
        else Bloco aprovado no Consenso
            Net-->>Coord: ESCROW_LOCK confirmado (TRAVADO)
        end
    end

    rect rgb(235, 255, 238)
        Note over Coord,Part: Fase 2 - Commit dos Assentos (2PC)
        Coord->>Coord: ConfirmarTransacao local
        Coord->>Part: POST /api/v1/transacoes/{id}/confirmar
        Coord-->>P: Reserva confirmada + Escrow TRAVADO
    end
```

### 5.3 Fluxograma de Ressincronização Pós-Queda e Defesa Anti-Adulteração

```mermaid
flowchart TD
    INI["No volta apos queda ou antes de propor bloco\nSincronizarComRede()"] --> BUSCA["Consulta GET /api/v1/ledger/blocos em todos os parceiros"]
    BUSCA --> VER_LOCAL["ValidarCadeiaCompleta(cadeiaLocal)\nHashes + Assinaturas + Reexecucao de TXs"]
    VER_LOCAL --> LOOP["Para cada cadeia remota recebida"]

    LOOP --> CHECK{"ValidarCadeiaCompleta(remota)\npassou?"}
    CHECK -->|"Nao (Adulterada)"| DESC["Descarta cadeia automaticamente\nIgnora no fraudador"]
    CHECK -->|"Sim (Integra)"| COMP{"Mais blocos que a melhor atual\n(ou empate com mais TXs)?"}

    COMP -->|"Sim"| SELEC["Seleciona como melhorCadeia"]
    COMP -->|"Nao"| PROX["Mantem melhorCadeia atual"]

    DESC --> FIM_LOOP
    SELEC --> FIM_LOOP["Fim das cadeias"]
    PROX --> FIM_LOOP

    FIM_LOOP --> SUBST{"Encontrou melhorCadeia?"}
    SUBST -->|"Sim"| APLICA["SubstituirCadeia(melhorCadeia)\nPersiste ledger atualizado em disco"]
    SUBST -->|"Nao"| MANTEM{"Cadeia local e integra?"}
    MANTEM -->|"Sim"| OK["Mantem estado local atual"]
    MANTEM -->|"Nao"| ERRO["Retorna ErrCadeiaLocalAdulterada"]
```

- **Recuperação no Boot ([`cmd/server/main.go`](../cmd/server/main.go)):** se o arquivo `dados/<empresa>_ledger.json` for corrompido em disco enquanto o servidor estava desligado, o nó emite alerta de integridade na inicialização e ressincroniza automaticamente com os nós honestos.

---

## 6. Auditoria Independente do Consórcio

O cliente auditor ([`cmd/auditor-client/main.go`](../cmd/auditor-client/main.go)) opera de forma autônoma (sem login nem cadastro em nenhuma empresa):

```mermaid
flowchart LR
    AUD["auditor-client\n(-resumo / -reserva / -chave / menu)"] -->|"GET /api/v1/ledger/blocos"| NA["Empresa A"]
    AUD -->|"GET /api/v1/ledger/blocos"| NB["Empresa B"]
    AUD -->|"GET /api/v1/ledger/blocos"| NC["Empresa C"]

    NA --> VALID["reconstruirEValidarCadeia()\nValidacao criptografica local independente"]
    NB --> VALID
    NC --> VALID

    VALID --> DIAG["Diagnostico por No:\nINTEGRO | OFFLINE | ADULTERADO/INVALIDO"]
    VALID --> ITIN["AuditarItinerario()\nEscrow + Trechos + Cancelamento + Reputacao"]
    VALID --> USR["AuditarUsuario()\nSaldo em Reais + Extrato + Nonce + Reputacao"]
```

---

## 7. Gráficos de Desempenho, Conservação de Reais e Roteiro de Demonstração

### 7.1 Conservação Exata de 750 Reais (Simulação de 30 Passageiros × 25 Reais)
Em execução do simulador ([`cmd/simulator/main.go`](../cmd/simulator/main.go)) — tanto em memória quanto contra os **3 servidores reais** — **30 passageiros concorrentes** (cada um com 25 reais, totalizando **750 reais emitidos**) disputam **5 vagas** de um itinerário multiempresa (`Empresa A: R$ 10,00` + `Empresa B: R$ 15,00`), confirmam viagem, liberam escrow e avaliam o motorista:

```mermaid
xychart-beta
    title "Conservacao Exata de 750 Reais na Blockchain"
    x-axis ["Emitido Total", "Saldo Passageiros", "Motorista A (Emp A)", "Motorista B (Emp B)"]
    y-axis "Reais (R$)" 0 --> 800
    bar [750, 625, 50, 75]
```

### 7.2 Concorrência 2PC + Escrow (30 Disputas Simultâneas vs. 5 Vagas)

```mermaid
xychart-beta
    title "Disputa Concorrente por 5 Vagas (Zero Overbooking)"
    x-axis ["Tentativas Simultaneas", "Confirmadas (Escrow+Release)", "Abortadas (Rollback 2PC)"]
    y-axis "Quantidade de Reservas" 0 --> 32
    bar [30, 5, 25]
```

### 7.3 Disponibilidade e Capacidade de Escrita por Cenário de Falhas

```mermaid
xychart-beta
    title "Nos Saudaveis vs. Quorum Minimo de Escrita (2 de 3)"
    x-axis ["3/3 Ativos", "2/3 (1 Queda)", "1/3 (2 Quedas - Somente Leitura)"]
    y-axis "Nos Saudaveis Ativos" 0 --> 4
    bar [3, 2, 1]
```

| Cenário no Consórcio | Quórum Necessário | Leitura (Saldo, Blocos, Reputação) | Escrita (Depósito, Saque, Escrow, Avaliação) | Comportamento da Rede |
| :---: | :---: | :---: | :---: | :--- |
| **3 de 3 servidores ativos** | `2` | Permitida | Permitida (`3/3`) | Operação normal com replicação total em tempo real. |
| **2 de 3 ativos (1 queda)** | `2` | Permitida | Permitida (`2/3`) | Tolera falha de 1 nó; ao retornar, o nó ressincroniza automaticamente. |
| **1 de 3 ativo (2 quedas)** | `2` | Permitida | Bloqueada (`ErrQuorumInsuficiente`) | **Modo somente leitura** para impedir *split-brain*. |
| **1 adulterado + 2 íntegros** | `2` | Permitida nos íntegros | Permitida apenas entre `2/3` íntegros | Propostas e cadeias do nó fraudador são rejeitadas e denunciadas pelo auditor. |

### 7.4 Comandos de Demonstração nos 3 PCs do Laboratório (`172.16.201.14`, `172.16.201.16`, `172.16.201.13`)

```bash
# 1. Subir os servidores nos 3 PCs (cada PC com seu ID e os IPs parceiros):
# PC 1 (172.16.201.14): VAIJUNTO_EMPRESA_ID=empresa-a, parceiros .16 e .13
# PC 2 (172.16.201.16): VAIJUNTO_EMPRESA_ID=empresa-b, parceiros .14 e .13
# PC 3 (172.16.201.13): VAIJUNTO_EMPRESA_ID=empresa-c, parceiros .14 e .16

# 2. Executar o simulador de carga real contra os 3 PCs:
docker run --rm vaijunto-node /app/simulator -passageiros 30 -ips 172.16.201.14,172.16.201.16,172.16.201.13

# 3. Abrir Auditor Independente consultando os 3 PCs:
docker run -it --rm -e VAIJUNTO_AUDITOR_NOS="http://172.16.201.14:3090,http://172.16.201.16:3090,http://172.16.201.13:3090" vaijunto-node /app/auditor-client

# 4. Simular adulteração de histórico no container da Empresa C (PC 3):
docker exec empresa-c sh -c "sed -i 's/deposito/fraude-adulterada/' /app/dados/empresa-c_ledger.json"
docker restart empresa-c
docker logs empresa-c
```
