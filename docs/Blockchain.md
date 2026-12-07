# Especificação Técnica da Blockchain — Consórcio VaiJunto (Problema 3)

Este documento detalha o funcionamento interno do livro-razão distribuído (*blockchain* permissionada de consórcio) implementado no pacote `vaijunto/internal/ledger`, sua integração ao consenso em `vaijunto/internal/consorcio` e a auditoria independente em `cmd/auditor-client`.

---

## 1. Modelo de Rede e Premissas de Segurança

- **Rede Permissionada de Consórcio:** operada pelos **3 nós servidores** das empresas participantes (`empresa-a`, `empresa-b`, `empresa-c`).
- **Sem Servidor Central e sem PoW:** como as empresas participantes são conhecidas, a rede utiliza quórum de maioria simples entre nós validadores autenticados por **Ed25519**, dispensando mineração computacional (*Proof of Work*) e permitindo confirmação determinística imediata.
- **Identidade Portátil do Usuário:** cada motorista e passageiro recebe um par de chaves **Ed25519** no cadastro (`internal/auth/usuarios.go`). Sua **chave pública hexadecimal** (32 bytes / 64 caracteres hex) é sua identidade global no livro-razão, desacoplada do servidor de origem.
- **Unidade Monetária (Token = Reais):** `1 real = R$ 1,00` (ex.: `25 reais = R$ 25,00`; suporta depósito via `CREDITO` e saque via `SAQUE`).

---

## 2. Estrutura do Bloco e Encadeamento Criptográfico (`internal/ledger/bloco.go`)

Cada bloco armazena um lote ordenado de transações e referencia o *hash* do bloco anterior.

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

### 2.2 Formato JSON do Bloco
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

### 2.3 Fórmula do Hash (`CalcularHash`)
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

### 2.4 Validação Estrutural (`ValidarCadeia`)
Uma cadeia `[]Bloco` só é considerada estruturalmente válida se:
1. Não estiver vazia e `cadeia[0].Hash == NovoBlocoInicial().Hash`;
2. Para todo bloco `i >= 1`: `cadeia[i].Index == cadeia[i-1].Index + 1`;
3. `cadeia[i].HashAnt == cadeia[i-1].Hash`;
4. `cadeia[i].Hash == cadeia[i].CalcularHash()`.

---

## 3. Transações, Payloads e Assinatura Digital (`transacao.go` e `assinatura.go`)

### 3.1 Envelope Comum da Transação
Toda operação gravada no livro-razão segue a estrutura `Transacao`:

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

A validação `VerificarTransacao(tx)` executa `ed25519.Verify(chavePublicaOrigem, dados, assinatura)`, garantindo autenticidade e não repúdio.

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

## 4. Máquina de Estados, Prevenção de Gasto Duplo e Reputação (`cadeia.go` e `reputacao.go`)

### 4.1 Modelo Baseado em Contas + Nonce
O estado derivado (`Estado`) mantém quatro estruturas determinísticas reconstruídas do zero a partir dos blocos (`reconstruirEstado`):
- `Saldos map[string]int64`
- `Nonces map[string]uint64`
- `TXsProcessadas map[string]bool`
- `Escrows map[string]*EstadoEscrow`

**Prevenção contra Gasto Duplo e Replay Attack:**
1. **`TXsProcessadas[tx.ID]`:** rejeita qualquer transação com ID já processado;
2. **`tx.Nonce > estado.Nonces[tx.Origem]`:** exige ordem estritamente crescente por conta emissora;
3. **Execução atômica por bloco (`validarBlocoSemTrava` + `clonarEstado`):** toda transação do bloco candidato é simulada em uma cópia isolada do estado antes de efetivar qualquer alteração em `Cadeia.Blocos` ou no arquivo JSON em disco.

### 4.2 Módulo de Reputação (`reputacao.go`)
- **`NovaTransacaoReputacao`:** valida categoria, nota (`1..5` para `AVALIACAO`, `0` para `NO_SHOW` e `DENUNCIA`), obrigatoriedade de comentário em denúncias e assina a `Transacao` com a chave privada do autor;
- **`ValidarAvaliacaoNaCadeia`:** executa `Cadeia.ValidarTransacao(tx)` e verifica com `VerificarAvaliacaoDuplicada` se o autor já avaliou aquele alvo na mesma reserva;
- **`ExtrairRegistrosReputacao` / `ConsultarReputacao`:** percorre todos os blocos da cadeia extraindo `AVALIACAO`, `NO_SHOW`, `DENUNCIA` e identificando automaticamente **`CANCELAMENTO_TARDIO`** ao cruzar transações `CANCELAMENTO` com o `InicioViagem` registrado no `ESCROW_LOCK` da mesma reserva. Como o índice é a chave pública do usuário, nenhuma empresa consegue ocultar ou apagar ocorrências mesmo que o motorista troque de empresa.

---

## 5. Consenso em Duas Fases, Quórum e Recuperação (`internal/consorcio/consenso.go`)

### 5.1 Fluxo de Submissão e Votação de Blocos
1. Antes de propor um bloco, `SubmeterTransacoes` verifica a integridade local (`VerificarIntegridadeLocal`) e sincroniza caso esteja atrás (`sincronizarComRede`).
2. Constrói o bloco, assina `bloco.Hash` em `Assinatura_Empresa` e executa:
   - **Fase 1 (*Prepare*):** valida via `ValidarPropostaBloco`, guarda em `propostasPendentes` e envia `POST /api/v1/ledger/propor` em paralelo aos parceiros.
   - **Quórum de Maioria:** `QuorumMinimo = (TotalNos / 2) + 1` (para 3 nós, quórum `= 2`). Se `votosFavoraveis < 2`, aborta (`POST /api/v1/ledger/abortar`) e retorna `ErrQuorumInsuficiente` (**modo somente leitura**) ou o motivo da rejeição.
   - **Fase 2 (*Commit*):** aplica localmente (`AdicionarBloco`) e envia `POST /api/v1/ledger/confirmar` aos parceiros.

### 5.2 Integração 2PC + Escrow
Em `CoordenadorTransacao.ReservarItinerarioComEscrow`:
1. **Prepare dos assentos** em todas as empresas envolvidas (com ordenação alfabética para evitar *deadlock* e TTL de segurança);
2. **Gravação do `ESCROW_LOCK` na blockchain** (entre o *Prepare* e o *Commit* dos assentos). Se o usuário não tiver saldo suficiente ou a rede estiver em modo somente leitura, todas as vagas preparadas sofrem *rollback*;
3. **Commit dos assentos** em todas as empresas.

### 5.3 Sincronização Pós-Queda e Defesa Anti-Adulteração
- **`ValidarCadeiaCompleta(blocos)`:** executa `ledger.ValidarCadeia`, valida `Assinatura_Empresa` para as chaves conhecidas do consórcio e reexecuta todas as transações em uma cadeia isolada em memória (`NovaCadeia("")` + `SubstituirCadeia`).
- **`SincronizarComRede`:** consulta `/api/v1/ledger/blocos` nos parceiros, **descarta imediatamente qualquer cadeia adulterada** e seleciona a cadeia íntegra com **maior quantidade de blocos** (desempatando pelo **maior número de transações**).
- **Recuperação no Boot (`cmd/server/main.go`):** se o arquivo `dados/<empresa>_ledger.json` for corrompido em disco enquanto o servidor estava desligado, o nó registra o alerta de integridade na inicialização e ressincroniza automaticamente com os nós honestos.

---

## 6. Auditoria Independente (`cmd/auditor-client/main.go`)

O cliente auditor opera de forma autônoma (sem login nem cadastro em nenhuma empresa):
- Busca `GET /api/v1/ledger/blocos` de todos os nós (`VAIJUNTO_AUDITOR_NOS`);
- Executa validação criptográfica local independente em cada resposta, classificando cada nó como **`ÍNTEGRO`**, **`OFFLINE`** ou **`ADULTERADO/INVÁLIDO`**;
- Reconstitui a trilha completa de qualquer reserva (`AuditarItinerario`: estado do escrow, repasses por trecho, cancelamento e reputação) ou de qualquer usuário (`AuditarUsuario`: saldo atual, nonce, extrato detalhado de movimentações e reputação pública completa).
