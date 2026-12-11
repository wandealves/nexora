# Nexora --- Documentação do Produto e Especificação Técnica

**Versão:** 1.2\
**Data:** 11/12/2026\
**Status:** Documento-base para definição e implementação\
**Idioma:** Português (Brasil)

**Alterações da versão 1.2**

-   Nome do produto definido como **Nexora** (antes "AI Workforce"),
    com descrição, slogan e conceito (ver seção 1).

**Alterações da versão 1.1**

-   Backend principal definido como **Go**; referências a .NET removidas.
-   Mobile definido como **Flutter**.
-   Tempo real definido como **SSE ou WebSocket** (SignalR removido).
-   Aprovação humana retirada do MVP (passa a ser posterior).
-   Isolamento de dados definido por cliente (Organization), com dados
    pertencentes ao usuário autenticado (ver 3.5).

------------------------------------------------------------------------

## 1. Visão geral

### Identidade do produto

| Item | Definição |
|---|---|
| Nome | **Nexora** |
| Descrição | AI Agent Platform |
| Slogan | *Build. Connect. Automate.* |
| Conceito | Uma plataforma para criar, conectar, orquestrar e gerenciar agentes inteligentes |

Nexora é uma plataforma para criação, gerenciamento e execução de
agentes de inteligência artificial. O produto combina o conceito de *AI
teammates* com um runtime independente de provedores de LLM,
ferramentas, memória persistente, automações, colaboração multiagente e
governança.

A plataforma deverá oferecer três modalidades:

-   **SaaS:** plataforma hospedada e gerenciada pelo fornecedor.
-   **Self-hosted:** instalação na infraestrutura do cliente.
-   **Hybrid:** plano de controle centralizado com execução em ambientes
    próprios ou na nuvem.

### 1.1 Objetivos

1.  Permitir criar agentes especializados com identidade, instruções,
    ferramentas e permissões próprias.
2.  Executar tarefas síncronas e assíncronas.
3.  Permitir que agentes deleguem e colaborem entre si.
4.  Suportar diferentes provedores e modelos, inclusive locais.
5.  Oferecer memória persistente e bases de conhecimento.
6.  Integrar ferramentas por APIs, MCP e conectores.
7.  Automatizar processos por workflows, eventos e agendamentos.
8.  Permitir aprovação humana para ações de risco.
9.  Medir qualidade, confiabilidade, latência e custo.
10. Garantir isolamento multi-tenant, segurança e auditabilidade.

### 1.2 Princípios de produto

-   **LLM agnostic:** agentes não devem estar vinculados a um fornecedor
    específico.
-   **Skill-first:** capacidades reutilizáveis devem ser definidas como
    skills e ferramentas.
-   **State-driven:** execuções devem ter estado persistente,
    checkpoints e recuperação.
-   **Zero-trust tools:** nenhuma ferramenta é confiável ou autorizada
    por padrão.
-   **Human-in-the-loop:** ações de risco devem poder exigir aprovação.
-   **Memory isolation:** memória deve respeitar tenant, workspace,
    projeto e agente.
-   **Cost governance:** toda execução deve ter limites e
    contabilização.
-   **Portable runtime:** execução local, self-hosted ou cloud deve usar
    contratos comuns.

------------------------------------------------------------------------

## 2. Escopo funcional

A plataforma será organizada nos seguintes módulos:

  -----------------------------------------------------------------------
  Código                  Módulo                  Responsabilidade
  ----------------------- ----------------------- -----------------------
  MOD-01                  Workspace e             Multi-tenancy, membros,
                          organizações            equipes e projetos

  MOD-02                  Agent Management        Cadastro, configuração
                                                  e ciclo de vida de
                                                  agentes

  MOD-03                  AI Providers            Provedores, modelos,
                                                  credenciais e
                                                  roteamento

  MOD-04                  Conversations           Conversas, mensagens,
                                                  anexos e canais

  MOD-05                  Agent Runtime           Execução, estado,
                                                  ferramentas, limites e
                                                  recuperação

  MOD-06                  Multi-Agent             Delegação, equipes e
                                                  colaboração

  MOD-07                  Tools & Integrations    Catálogo, conectores,
                                                  MCP e APIs

  MOD-08                  Computer Use            Navegador, terminal,
                                                  arquivos e ambientes
                                                  isolados

  MOD-09                  Memory                  Memória de trabalho,
                                                  episódica, semântica e
                                                  procedural

  MOD-10                  Knowledge Base          Ingestão, indexação,
                                                  RAG e citações

  MOD-11                  Skills                  Capacidades
                                                  reutilizáveis e
                                                  versionadas

  MOD-12                  Workflow Engine         Processos visuais e
                                                  execução por etapas

  MOD-13                  Routines                Agendamentos, eventos e
                                                  gatilhos

  MOD-14                  Approval Center         Aprovações humanas e
                                                  políticas de risco

  MOD-15                  Voice & Meetings        Voz, transcrição,
                                                  reuniões e atas

  MOD-16                  Collaboration           Canais, menções e
                                                  colaboração entre
                                                  usuários/agentes

  MOD-17                  Observability & FinOps  Logs, métricas, traces,
                                                  avaliação e custos

  MOD-18                  Administration          Segurança, planos,
                                                  auditoria e
                                                  administração
  -----------------------------------------------------------------------

### 2.1 Workspace e organizações

Requisitos:

-   Criar, editar, arquivar e excluir organizações e workspaces.
-   Convidar, remover, bloquear e gerenciar membros.
-   Criar equipes, projetos e grupos.
-   Compartilhar agentes, skills e bases de conhecimento.
-   Configurar permissões por organização, workspace, equipe e projeto.
-   Registrar alterações administrativas.
-   Permitir que um usuário participe de múltiplos workspaces.

Hierarquia conceitual:

``` text
Platform
└── Organization
    ├── Members
    └── Workspaces
        ├── Teams
        ├── Projects
        ├── Agents
        ├── Conversations
        ├── Workflows
        ├── Knowledge Bases
        └── Integrations
```

### 2.2 Agent Management

Cada agente é uma entidade persistente independente do modelo ou
framework de execução.

Campos principais:

  Campo            Tipo conceitual   Descrição
  ---------------- ----------------- ---------------------------------
  Id               UUID              Identificador
  OrganizationId   UUID              Tenant proprietário (cliente)
  OwnerUserId      UUID              Usuário dono do agente
  WorkspaceId      UUID              Workspace
  Name             String            Nome
  Description      String            Descrição
  Avatar           String/URL        Avatar
  Role             String            Cargo ou especialidade
  Personality      Text              Personalidade
  Instructions     Text              Instruções principais
  Objectives       JSON              Objetivos
  ProviderId       UUID              Provedor padrão
  ModelId          String            Modelo padrão
  AutonomyLevel    Enum              Nível de autonomia
  Status           Enum              Draft, Active, Paused, Archived
  CreatedAt        DateTime          Criação
  UpdatedAt        DateTime          Atualização

Funcionalidades:

-   Criar, editar, duplicar, testar, publicar, pausar, retomar, arquivar
    e excluir.
-   Versionar instruções e configurações.
-   Restaurar versão anterior.
-   Exportar e importar configuração.
-   Associar skills, ferramentas, memórias e bases de conhecimento.
-   Definir limites de execução e custos.
-   Definir agentes autorizados para colaboração.
-   Definir critérios de conclusão e escalonamento.

#### Níveis de autonomia

1.  **Assistente:** responde, sem executar ações externas.
2.  **Assistido:** executa ações autorizadas, solicitando aprovação
    conforme política.
3.  **Autônomo controlado:** executa dentro de permissões, orçamento e
    limites.
4.  **Proativo:** monitora eventos e inicia tarefas previamente
    autorizadas.

Autonomia não substitui autorização. Toda ação deve passar por políticas
de acesso, risco e limites.

### 2.3 Templates de agentes

Biblioteca inicial sugerida:

-   Gestão: Executive Assistant, Project Manager.
-   Desenvolvimento: Software Engineer, Code Reviewer, QA Engineer.
-   Dados: Data Analyst, BI Specialist.
-   Marketing: Social Media, Copywriter.
-   Vendas: Sales Assistant, Lead Researcher.
-   Financeiro: Financial Analyst.
-   Atendimento: Customer Support.
-   Pesquisa: Research Assistant.
-   Segurança: Security Analyst.

Templates devem ser versionados e permitir personalização sem alterar o
template original.

### 2.4 AI Providers e modelos

Provedores planejados:

-   OpenAI.
-   Anthropic.
-   Google Gemini.
-   xAI.
-   DeepSeek.
-   Groq.
-   Ollama.
-   LM Studio.
-   vLLM.
-   Endpoints compatíveis com API OpenAI.

Funcionalidades:

-   Cadastrar provedores e endpoints.
-   Guardar credenciais em vault criptografado.
-   Testar conectividade.
-   Listar e configurar modelos.
-   Definir parâmetros de geração.
-   Configurar timeout, rate limit e limites de contexto.
-   Definir modelo reserva (fallback).
-   Medir disponibilidade, latência e consumo.
-   Configurar BYOK (*Bring Your Own Key*).
-   Roteamento por tarefa, custo, latência, capacidade e política de
    privacidade.

O Model Router deverá considerar complexidade da tarefa, suporte a tool
calling, tamanho de contexto, custo, disponibilidade, latência e
requisitos de dados.

### 2.5 Conversations

Funcionalidades:

-   Criar, renomear, arquivar e excluir conversas.
-   Enviar e editar mensagens.
-   Regenerar respostas.
-   Interromper e retomar execuções.
-   Buscar histórico.
-   Anexar documentos, imagens e áudio.
-   Exibir ferramentas utilizadas e resultados.
-   Exibir tarefas delegadas e aprovações pendentes.
-   Compartilhar conversas conforme permissões.
-   Criar conversas individuais, em grupo, por projeto ou workflow.

A interface deve mostrar status da execução, agente responsável,
progresso, artefatos produzidos e consumo. Não deve expor raciocínio
interno privado do modelo; pode apresentar resumos de atividade e
justificativas adequadas.

### 2.6 Agent Runtime

Responsabilidades:

1.  Receber uma solicitação ou evento.
2.  Validar identidade, tenant e permissões.
3.  Carregar versão publicada do agente.
4.  Recuperar contexto e memórias autorizadas.
5.  Recuperar skills e ferramentas permitidas.
6.  Selecionar modelo.
7.  Executar inferência.
8.  Validar solicitações de ferramentas.
9.  Executar ferramentas em ambiente apropriado.
10. Persistir estado, resultados e eventos.
11. Solicitar aprovação quando necessário.
12. Finalizar ou suspender a execução.

Requisitos técnicos:

-   Execução assíncrona.
-   Streaming.
-   Cancelamento.
-   Checkpoints.
-   Retomada após falha.
-   Retry com backoff e classificação de erros.
-   Timeout.
-   Limite de iterações e chamadas de ferramentas.
-   Idempotência.
-   Controle de concorrência.
-   Orçamento máximo por execução.
-   Rastreamento distribuído.
-   Estados persistentes e transições válidas.

Estados sugeridos:

`Queued`, `Running`, `WaitingForApproval`, `WaitingForInput`,
`Succeeded`, `Failed`, `Cancelled`, `TimedOut`.

### 2.7 Multi-Agent Collaboration

Funcionalidades:

-   Criar equipes de agentes.
-   Definir supervisor e especialistas.
-   Delegar e transferir tarefas.
-   Criar subtarefas e dependências.
-   Executar tarefas em sequência ou paralelo.
-   Compartilhar resultados e artefatos com escopo autorizado.
-   Solicitar revisão cruzada.
-   Consolidar resultados.
-   Escalonar para humanos.

Estratégias:

  Estratégia           Descrição
  -------------------- -------------------------------------
  Supervisor           Um agente coordena especialistas
  Sequential           Execução em sequência
  Parallel             Execução paralela
  Hierarchical         Coordenação em níveis
  Debate               Análises independentes e comparação
  Review               Revisão de entregáveis
  Dynamic delegation   Delegação conforme necessidade

Controles obrigatórios: limite de profundidade de delegação, prevenção
de ciclos, orçamento global, prazo, deduplicação de tarefas e
rastreabilidade de handoffs.

### 2.8 Tools e integrações

Categorias:

-   Comunicação: Gmail, Outlook, Slack.
-   Gestão: Jira, Linear, Trello.
-   Desenvolvimento: GitHub, GitLab, Bitbucket.
-   Documentos: Google Drive, OneDrive.
-   Dados: PostgreSQL, SQL Server e APIs.
-   CRM: Salesforce, HubSpot.
-   Automação: Webhooks e REST.
-   Navegação: Browser.
-   Arquivos: File System.
-   Ferramentas padronizadas: MCP.

Protocolos e formatos:

-   REST.
-   Webhooks.
-   OpenAPI.
-   MCP.
-   Adaptadores internos tipados.

Funcionalidades:

-   Catálogo de ferramentas.
-   Conexão e autenticação.
-   OAuth quando disponível.
-   Configuração de credenciais.
-   Habilitação por agente.
-   Escopos de acesso.
-   Validação de argumentos.
-   Rate limiting.
-   Timeout.
-   Histórico de execução.
-   Auditoria e versionamento.

### 2.9 Computer Use

Capacidades planejadas:

**Browser** - Abrir páginas e navegar. - Clicar e preencher
formulários. - Pesquisar e extrair informações. - Baixar e enviar
arquivos. - Capturar screenshots. - Utilizar sessões autenticadas
isoladas.

**Terminal** - Executar comandos autorizados. - Executar Python, Bash e
PowerShell. - Executar testes e scripts. - Instalar dependências
permitidas.

**Arquivos** - Criar, ler, editar e organizar arquivos. - Pesquisar
documentos. - Gerar PDFs, planilhas e apresentações. - Compactar e
descompactar arquivos.

Toda execução de código deve ocorrer em sandbox isolado, com limites de
CPU, memória, disco, tempo e rede. Não considerar apenas diretórios
separados como isolamento de segurança suficiente.

### 2.10 Memory System

Tipos:

  Tipo           Finalidade
  -------------- ------------------------------------
  Working        Contexto da execução atual
  Conversation   Histórico de conversa
  Episodic       Experiências e tarefas anteriores
  Semantic       Fatos e conhecimentos
  Procedural     Procedimentos
  User           Preferências autorizadas
  Shared         Memória compartilhada sob política

Funcionalidades:

-   Armazenar, recuperar, atualizar e excluir.
-   Busca semântica e filtros.
-   Consolidação e deduplicação.
-   Detecção de conflito.
-   Validade e expiração.
-   Proveniência e confiança.
-   Classificação de sensibilidade.
-   Escopo de compartilhamento.
-   Política de retenção.

Toda memória deverá registrar origem, escopo, tenant e permissões.
Conteúdo de memória não poderá ampliar privilégios do agente.

### 2.11 Knowledge Base e RAG

Fontes:

-   PDF, DOCX, XLSX, CSV, TXT, Markdown e HTML.
-   URLs e APIs.
-   Pastas e fontes conectadas.
-   Bancos de dados autorizados.

Pipeline:

``` text
Source
  -> Parser
  -> Text Extraction
  -> Normalization
  -> Chunking
  -> Embeddings
  -> Vector / Full-text Index
  -> Retrieval
  -> Reranking (opcional)
  -> Context Assembly
  -> Agent
```

Funcionalidades:

-   Criar bases.
-   Ingerir e remover documentos.
-   Reindexar.
-   Atualização incremental.
-   Busca semântica e híbrida.
-   Filtros por metadados.
-   Controle de acesso por documento.
-   Citações e referências de origem.
-   Monitoramento de ingestão.

### 2.12 Skills System

Uma Skill descreve uma capacidade reutilizável, com instruções,
exemplos, referências e, opcionalmente, scripts.

Estrutura sugerida:

``` text
skill/
├── skill.md
├── instructions.md
├── metadata.json
├── examples/
├── references/
└── scripts/
```

Funcionalidades:

-   Criar, editar, importar e exportar.
-   Versionar e publicar.
-   Compartilhar.
-   Instalar em agentes.
-   Definir dependências e compatibilidade.
-   Definir permissões necessárias.
-   Validar conteúdo e scripts.

Skills não devem executar código implicitamente. Scripts devem passar
pelo Tool Runtime e pelas políticas de segurança.

### 2.13 Workflow Engine

Funcionalidades:

-   Criar e versionar workflows.
-   Editor visual drag-and-drop.
-   Nós de agente, ferramenta, condição, espera e aprovação.
-   Execução sequencial e paralela.
-   Ramificações.
-   Loops com limites.
-   Dependências.
-   Tratamento de falhas.
-   Reexecução de etapas.
-   Histórico e checkpoints.

Exemplo:

``` text
Trigger
  -> Agent Analysis
  -> Agent Execution
  -> Agent Review
  -> Human Approval
  -> Completion
```

### 2.14 Routines e automações

Gatilhos:

-   Cron/agendamento.
-   Webhook.
-   Novo e-mail ou mensagem.
-   Novo arquivo.
-   Evento de sistema.
-   Alteração de dados.
-   Evento de outro agente.
-   Condição monitorada.
-   Execução manual.

Requisitos: timezone, concorrência, deduplicação, retry, notificações,
histórico, pausa/retomada e orçamento por rotina.

### 2.15 Approval Center

Ações configuráveis:

  Ação                               Política sugerida
  ---------------------------------- -----------------------
  Consultar documentos autorizados   Automática
  Pesquisar na internet              Automática
  Criar rascunho de e-mail           Automática
  Enviar e-mail                      Configurável
  Excluir arquivos                   Aprovação
  Publicar conteúdo                  Aprovação
  Realizar pagamento                 Aprovação obrigatória
  Alterar produção                   Aprovação obrigatória

Funcionalidades:

-   Aprovar, rejeitar ou solicitar alteração.
-   Delegar aprovação.
-   Definir aprovadores e validade.
-   Notificar responsáveis.
-   Registrar justificativa e histórico.
-   Cancelar solicitações.

A aprovação deve estar vinculada ao payload exato da ação. Se parâmetros
ou contexto relevante mudarem, a aprovação deve ser invalidada.

### 2.16 Voice e Meetings

-   Speech-to-Text e Text-to-Speech.
-   Conversação por voz.
-   Seleção de voz e idioma.
-   Transcrição.
-   Resumos e atas.
-   Extração de decisões e tarefas.
-   Integrações com Meet, Teams e Zoom conforme APIs e permissões.

Captura e processamento de áudio devem respeitar consentimento,
legislação e políticas do serviço conectado.

### 2.17 Collaboration e canais externos

Canais internos:

-   Canais por equipe e projeto.
-   Conversas em grupo.
-   Menções a usuários e agentes.
-   Arquivos e notificações.
-   Histórico de atividades.

Canais externos planejados:

-   Slack.
-   Microsoft Teams.
-   Discord.
-   Telegram.
-   WhatsApp Business.
-   E-mail.
-   Webchat.
-   API própria.

### 2.18 Observability, Evaluation e FinOps

Observabilidade:

-   Logs estruturados.
-   Métricas.
-   Traces distribuídos.
-   Latência e duração.
-   Erros e retries.
-   Ferramentas chamadas.
-   Modelo utilizado.
-   Tokens e artefatos.
-   Status e resultado das tarefas.

FinOps:

-   Custo por execução, agente, modelo, usuário e workspace.
-   Consumo diário e mensal.
-   Limites e alertas.
-   Previsão de consumo.
-   Comparação de provedores.
-   Bloqueio por orçamento.

Avaliação:

-   Taxa de conclusão.
-   Taxa de falha.
-   Qualidade e precisão.
-   Cumprimento de políticas.
-   Taxa de retrabalho.
-   Avaliação humana.
-   Avaliação automatizada com datasets e critérios versionados.

Kill switch:

-   Interromper execução.
-   Pausar agente.
-   Bloquear ferramenta.
-   Revogar credenciais.
-   Suspender provedor.
-   Cancelar rotinas.
-   Suspender novas execuções do workspace.

### 2.19 Administration

-   Usuários e organizações.
-   Planos e limites.
-   Armazenamento e consumo.
-   Políticas globais.
-   Provedores e integrações.
-   Auditoria.
-   Sessões e chaves.
-   Exportação e exclusão de dados.
-   Configurações de retenção.

Papéis iniciais:

  Papel                Responsabilidade
  -------------------- ------------------------------
  Platform Admin       Administração da plataforma
  Organization Owner   Controle da organização
  Organization Admin   Administração organizacional
  Workspace Admin      Gestão do workspace
  Team Manager         Gestão de equipes
  Agent Manager        Configuração de agentes
  Member               Utilização
  Viewer               Somente leitura

------------------------------------------------------------------------

## 3. Requisitos de segurança

### 3.1 Autenticação

-   E-mail e senha.
-   OAuth2/OIDC.
-   Login Google e Microsoft.
-   MFA.
-   Gestão de sessão e refresh token.
-   Revogação de sessões.
-   Política de senha.

### 3.2 Autorização

Implementar RBAC combinado com políticas contextuais (ABAC/policy-based
authorization).

A decisão deve considerar organização, workspace, usuário, agente,
ferramenta, operação, recurso, ambiente e risco.

### 3.3 Credenciais

-   Vault ou armazenamento criptografado com chave gerenciada.
-   Separação por tenant.
-   Rotação e revogação.
-   Auditoria de acesso.
-   Segredos nunca devem ser incluídos em prompts, memória, logs ou
    respostas.
-   Preferir credenciais de curta duração e escopos mínimos.

### 3.4 Segurança de agentes e ferramentas

-   Tratar documentos, páginas, mensagens e resultados externos como
    dados não confiáveis.
-   Mitigar prompt injection.
-   Validar argumentos de ferramentas com schemas.
-   Aplicar allowlist e políticas por ferramenta.
-   Restringir rede e destinos.
-   Isolar processos e containers.
-   Limitar CPU, memória, disco e tempo.
-   Controlar leitura e escrita de arquivos.
-   Exigir aprovação para ações de risco.
-   Auditar todas as ações relevantes.
-   Não permitir que conteúdo recuperado altere permissões ou políticas.

### 3.5 Multi-tenancy

**Fronteira de isolamento:** o tenant é o **cliente** (`Organization`).
Dentro do cliente, os dados pertencem ao **usuário autenticado** que os
criou.

-   O `OrganizationId` e o `UserId` vêm sempre da sessão autenticada
    (token). Nunca são aceitos a partir do corpo da requisição, de
    parâmetros ou de conteúdo gerado pelo agente.
-   Toda entidade de negócio possui `OrganizationId` e `OwnerUserId`.
-   Por padrão, cada usuário vê e altera apenas os próprios recursos
    (agentes, conversas, tarefas, memórias, documentos, credenciais).
-   O compartilhamento com outros usuários do mesmo cliente é explícito
    e controlado por permissão. Nunca é possível compartilhar entre
    clientes.
-   O Workspace organiza recursos dentro do cliente, mas não é uma
    fronteira de segurança.
-   O agente executa com a identidade e as permissões do usuário
    dono da execução e nunca acessa dados de outro usuário ou cliente.
-   Isolamento lógico obrigatório.
-   `OrganizationId` em entidades de negócio ou relação explícita com
    tenant.
-   Filtros de tenant em todas as consultas.
-   PostgreSQL Row Level Security como defesa adicional.
-   Testes automatizados de acesso cruzado.
-   Isolamento de objetos, vetores, arquivos, logs e credenciais.

### 3.6 LGPD

-   Finalidade e base legal documentadas.
-   Minimização de dados.
-   Retenção configurável.
-   Exportação e exclusão.
-   Gestão de consentimento quando aplicável.
-   Registro de acesso e incidentes.
-   Controle de operadores e subprocessadores.

------------------------------------------------------------------------

## 4. Requisitos não funcionais

  -----------------------------------------------------------------------
  ID                      Requisito               Meta inicial
  ----------------------- ----------------------- -----------------------
  RNF-001                 Escalabilidade          Suportar múltiplos
                                                  tenants

  RNF-002                 Disponibilidade         Meta inicial SaaS de
                                                  99,5%

  RNF-003                 API                     p95 inferior a 500 ms
                                                  para operações sem
                                                  inferência LLM, a
                                                  validar

  RNF-004                 Segurança               Isolamento e
                                                  autorização por tenant

  RNF-005                 Persistência            Execuções recuperáveis

  RNF-006                 Observabilidade         Logs, métricas e traces

  RNF-007                 Portabilidade           Deploy por containers

  RNF-008                 Compatibilidade         Múltiplos provedores

  RNF-009                 Internacionalização     Português e inglês

  RNF-010                 Resiliência             Retry e recuperação

  RNF-011                 Auditoria               Registro de ações
                                                  relevantes

  RNF-012                 Extensibilidade         Skills, plugins e
                                                  conectores

  RNF-013                 Privacidade             Isolamento e retenção
                                                  configurável

  RNF-014                 Manutenibilidade        Arquitetura modular
  -----------------------------------------------------------------------

As metas devem ser confirmadas por testes de carga, segurança e
disponibilidade antes de serem divulgadas como SLA.

------------------------------------------------------------------------

## 5. Interfaces da plataforma

### 5.1 Web

Telas previstas:

1.  Dashboard.
2.  Agents.
3.  Agent Details.
4.  Agent Builder.
5.  Conversations.
6.  Channels.
7.  Teams.
8.  Projects.
9.  Tasks.
10. Workflows.
11. Routines.
12. Approvals.
13. Tools.
14. Integrations.
15. Providers.
16. Models.
17. Memory.
18. Knowledge Bases.
19. Skills.
20. Execution Environments.
21. Observability.
22. FinOps.
23. Audit Logs.
24. Members.
25. Organization Settings.
26. Billing.

### 5.2 Desktop

-   Conversar com agentes.
-   Executar agentes localmente.
-   Acessar arquivos e navegador.
-   Conectar modelos locais.
-   Monitorar tarefas.
-   Gerenciar ambientes e configurações.

Tecnologia sugerida: Tauri.

### 5.3 Mobile

-   Conversas.
-   Criação de tarefas.
-   Acompanhamento de execuções.
-   Aprovações.
-   Notificações.
-   Envio de documentos.
-   Acesso a equipes e canais.
-   Interrupção de tarefas.

Tecnologia definida: Flutter.

------------------------------------------------------------------------

## 6. Arquitetura técnica

Regra de atualização tecnológica: Sempre utilize versões estáveis mais recentes das linguagens, frameworks e bibliotecas. Antes de iniciar o desenvolvimento, consulte as fontes oficiais para verificar as versões disponíveis. Não assuma versões com base no conhecimento anterior do modelo. Registre as versões utilizadas nos arquivos de configuração do projeto e mantenha a compatibilidade entre dependências.

### 6.1 Stack recomendada

  Camada               Tecnologia
  -------------------- -------------------------------------
  Backend principal    Go (Golang)
  Frontend             React + TypeScript
  Desktop              Tauri
  Mobile               Flutter
  Agent Engine         Python + FastAPI
  Orquestração         Runtime próprio, LangGraph opcional
  Banco                PostgreSQL
  Vetores              pgvector
  Cache                Redis
  Mensageria           RabbitMQ
  Object Storage       S3 compatível / Garage
  Browser Automation   Playwright
  Containers           Docker
  Observabilidade      OpenTelemetry
  Dashboards           Grafana
  Identidade           OpenID Connect
  Contratos API        OpenAPI

### 6.2 Responsabilidades tecnológicas

**Go** - Identidade e autorização. - Organizações e workspaces. -
Cadastro e configuração de agentes. - Conversas e tarefas. - Workflows e
aprovações. - Integrações administrativas. - Billing e FinOps. - APIs
públicas.

**Python** - Agent Runtime. - Adaptadores de modelos. - Model Router. -
Tool calling. - Memória. - RAG. - Orquestração multiagente. - Execução e
avaliação.

### 6.3 Diagrama lógico

``` text
Web / Desktop / Mobile
          |
          v
   API Gateway / BFF
          |
          v
   Backend Go
   |   |    |    |
   |   |    |    +-- Billing / FinOps
   |   |    +------- Approvals / Audit
   |   +------------ Agents / Tasks
   +---------------- Identity / Tenants
          |
          | REST / Events / Messaging
          v
   Python Agent Engine
   |       |        |
   |       |        +-- Memory / RAG
   |       +----------- Tool Runtime
   +------------------- Model Router
          |
          v
   Infrastructure
   |-- PostgreSQL / pgvector
   |-- Redis
   |-- RabbitMQ
   |-- Object Storage
   |-- Docker Sandboxes
   +-- OpenTelemetry
          |
          v
   External Providers
   |-- OpenAI
   |-- Anthropic
   |-- Gemini
   |-- xAI
   |-- DeepSeek
   |-- Ollama / vLLM
   +-- MCP / REST APIs
```

### 6.4 Agent Engine independente de LLM

Definir contratos próprios para provedores, ferramentas, memória e
runtime. Exemplo conceitual:

``` python
from typing import Protocol, Any

class ModelProvider(Protocol):
    async def generate(self, request: Any) -> Any: ...
    async def stream(self, request: Any): ...
    async def health_check(self) -> bool: ...

class ToolExecutor(Protocol):
    async def execute(
        self,
        tool: str,
        arguments: dict,
        context: Any
    ) -> Any: ...

class MemoryProvider(Protocol):
    async def retrieve(self, query: str, context: Any) -> list: ...
    async def store(self, memory: Any, context: Any) -> None: ...

class AgentRuntime(Protocol):
    async def execute(self, task: Any) -> Any: ...
```

Os contratos de produção devem incluir tipos explícitos, erros
padronizados, streaming, cancelamento, capacidades do modelo, timeout,
telemetria e contexto de segurança.

### 6.5 Control Plane e Runtime

**Control Plane** - Organizações. - Usuários. - Configuração de
agentes. - Políticas. - Billing. - Gestão de runtimes. - Observabilidade
central.

**Runtime** - Execução de agentes. - Ferramentas. - Browser. - Memória
operacional. - Arquivos. - Modelos locais ou remotos.

O runtime deve autenticar-se no Control Plane, receber configurações
autorizadas e enviar eventos e resultados. A comunicação deve utilizar
identidade de workload, tokens de curta duração e TLS.

### 6.6 Estratégias de implantação

-   **Cloud:** execução em containers hospedados.
-   **Self-hosted:** instalação no ambiente do cliente.
-   **Hybrid:** Control Plane SaaS com Agent Host próprio ou cloud.

------------------------------------------------------------------------

## 7. Modelo de dados

Entidades principais:

  Entidade             Finalidade
  -------------------- --------------------------------------
  Organizations        Organizações
  Workspaces           Ambientes
  Users                Usuários
  Memberships          Participação
  Teams                Equipes
  Projects             Projetos
  Agents               Agentes
  AgentVersions        Versões
  AgentInstructions    Instruções
  AgentSkills          Skills associadas
  AgentTools           Ferramentas autorizadas
  AIProviders          Provedores
  AIModels             Modelos
  Conversations        Conversas
  Messages             Mensagens
  Tasks                Tarefas
  TaskExecutions       Execuções
  AgentHandoffs        Delegações
  Workflows            Workflows
  WorkflowNodes        Etapas
  WorkflowExecutions   Execuções
  Routines             Rotinas
  Approvals            Aprovações
  Memories             Memórias
  KnowledgeBases       Bases
  Documents            Documentos
  DocumentChunks       Fragmentos
  Skills               Habilidades
  Integrations         Integrações
  Credentials          Referências a credenciais protegidas
  ToolExecutions       Execuções de ferramentas
  AuditLogs            Auditoria
  UsageRecords         Consumo
  CostRecords          Custos
  EvaluationResults    Avaliações

### 7.1 Regras de persistência

-   Entidades de negócio devem possuir `OrganizationId` (cliente) e
    `OwnerUserId` (usuário dono), preenchidos a partir da sessão
    autenticada.
-   Consultas devem aplicar isolamento multi-tenant.
-   RLS pode ser usado como camada adicional.
-   Credenciais devem ficar em vault, não em tabelas de texto aberto.
-   Execuções e mensagens devem ter IDs de correlação.
-   Eventos financeiros devem ser auditáveis e corrigidos por
    lançamentos compensatórios.
-   Dados de memória e vetores devem carregar metadados de tenant e
    autorização.

------------------------------------------------------------------------

## 8. API Design

Prefixo: `/api/v1`.

### 8.1 Agents

  Método   Endpoint                   Descrição
  -------- -------------------------- -----------
  GET      `/agents`                  Listar
  GET      `/agents/{id}`             Consultar
  POST     `/agents`                  Criar
  PUT      `/agents/{id}`             Atualizar
  DELETE   `/agents/{id}`             Excluir
  POST     `/agents/{id}/activate`    Ativar
  POST     `/agents/{id}/pause`       Pausar
  POST     `/agents/{id}/duplicate`   Duplicar
  GET      `/agents/{id}/versions`    Versões
  POST     `/agents/{id}/publish`     Publicar
  POST     `/agents/{id}/test`        Testar

### 8.2 Conversations

  Método   Endpoint                         Descrição
  -------- -------------------------------- -----------------
  GET      `/conversations`                 Listar
  POST     `/conversations`                 Criar
  GET      `/conversations/{id}`            Consultar
  POST     `/conversations/{id}/messages`   Enviar mensagem
  GET      `/conversations/{id}/messages`   Histórico
  POST     `/conversations/{id}/stop`       Interromper
  POST     `/conversations/{id}/archive`    Arquivar

### 8.3 Tasks

  Método   Endpoint                   Descrição
  -------- -------------------------- ------------
  GET      `/tasks`                   Listar
  POST     `/tasks`                   Criar
  GET      `/tasks/{id}`              Consultar
  POST     `/tasks/{id}/execute`      Executar
  POST     `/tasks/{id}/cancel`       Cancelar
  POST     `/tasks/{id}/retry`        Reexecutar
  GET      `/tasks/{id}/executions`   Histórico

### 8.4 Multi-Agent

``` text
GET    /teams
POST   /teams
GET    /teams/{id}
PUT    /teams/{id}
POST   /teams/{id}/agents
DELETE /teams/{id}/agents/{agentId}

POST   /agents/{id}/delegate
GET    /tasks/{id}/handoffs
POST   /tasks/{id}/handoffs
```

### 8.5 Providers

``` text
GET    /providers
POST   /providers
PUT    /providers/{id}
DELETE /providers/{id}
GET    /models
POST   /models
POST   /providers/{id}/test
```

### 8.6 Workflows

``` text
GET    /workflows
POST   /workflows
GET    /workflows/{id}
PUT    /workflows/{id}
POST   /workflows/{id}/publish
POST   /workflows/{id}/execute
POST   /workflows/{id}/pause
GET    /workflows/{id}/executions
```

### 8.7 Demais recursos

``` text
/api/v1/memories
/api/v1/knowledge-bases
/api/v1/skills
/api/v1/tools
/api/v1/integrations
/api/v1/routines
/api/v1/approvals
/api/v1/usage
/api/v1/costs
/api/v1/audit-logs
/api/v1/evaluations
```

### 8.8 Real-time

Usar SSE (Server-Sent Events) ou WebSocket para:

-   Mensagens e streaming.
-   Status de agentes.
-   Progresso de tarefas.
-   Aprovações.
-   Delegações.
-   Notificações.
-   Eventos de workflow.

------------------------------------------------------------------------

## 9. Estrutura de repositórios

Organização inicial sugerida:

``` text
nexora/
├── docs/
├── ai-platform-api/          # Go
│   ├── cmd/
│   │   └── api/
│   ├── internal/
│   │   ├── modules/
│   │   │   ├── identity/
│   │   │   ├── organizations/
│   │   │   ├── agents/
│   │   │   ├── conversations/
│   │   │   ├── tasks/
│   │   │   ├── workflows/
│   │   │   ├── integrations/
│   │   │   ├── approvals/
│   │   │   └── billing/
│   │   ├── platform/         # db, auth, tenancy, telemetry
│   │   └── shared/
│   ├── api/                  # contratos OpenAPI
│   ├── migrations/
│   └── go.mod
├── ai-agent-engine/
│   ├── app/
│   │   ├── runtime/
│   │   ├── providers/
│   │   ├── orchestration/
│   │   ├── memory/
│   │   ├── tools/
│   │   ├── workflows/
│   │   ├── knowledge/
│   │   ├── evaluation/
│   │   ├── security/
│   │   └── api/
│   ├── tests/
│   └── pyproject.toml
├── ai-platform-mobile/       # Flutter
├── ai-platform-web/
│   ├── src/
│   │   ├── app/
│   │   ├── features/
│   │   ├── components/
│   │   ├── services/
│   │   └── shared/
│   └── tests/
├── ai-agent-host/
└── infrastructure/
    ├── docker/
    ├── compose/
    ├── database/
    ├── monitoring/
    ├── gateway/
    └── deployment/
```

Recomendação: iniciar com backend Go modular e Agent Engine Python
separada. Não transformar cada módulo em microsserviço independente
antes de haver necessidade operacional.

------------------------------------------------------------------------

## 10. Roadmap

### Fase 1 --- Core Platform

-   Autenticação e workspace.
-   Cadastro e configuração de agentes.
-   Provedores e modelos.
-   Conversas persistentes.
-   Runtime inicial.
-   Streaming.
-   Tool calling básico.
-   Memória básica.
-   Interface web.
-   Logs e limites de execução.

### Fase 2 --- Agent Capabilities

-   MCP.
-   Skills.
-   Knowledge Base e RAG.
-   Browser Automation.
-   Tarefas assíncronas.
-   Approval Center.
-   Sandbox inicial.

### Fase 3 --- Multi-Agent

-   Equipes.
-   Supervisor.
-   Delegação.
-   Execução paralela.
-   Revisão entre agentes.
-   Canais compartilhados.

### Fase 4 --- Automation

-   Workflow Engine.
-   Routines.
-   Scheduler.
-   Webhooks.
-   Integrações externas.

### Fase 5 --- Governance

-   OpenTelemetry.
-   FinOps.
-   Avaliação de agentes.
-   Auditoria.
-   Kill Switch.
-   Políticas avançadas.

### Fase 6 --- Ecosystem

-   Desktop.
-   Mobile.
-   Voice.
-   Meetings.
-   Marketplace.
-   Self-hosted Agent Host.

### 10.1 Escopo do MVP

  Funcionalidade               MVP
  ---------------------------- -----------
  Cadastro e autenticação      Sim
  Workspace                    Sim
  Criar e configurar agentes   Sim
  OpenAI-compatible            Sim
  Ollama                       Sim
  Conversas persistentes       Sim
  Streaming                    Sim
  Tool calling                 Sim
  Memória básica               Sim
  Execução de tarefas          Sim
  Aprovação humana             Posterior
  Multi-Agent                  Posterior
  Workflow visual              Posterior
  Computer Use                 Posterior
  Voice                        Posterior
  Mobile                       Posterior

O MVP deve completar uma jornada: criar agente, selecionar modelo,
conversar, executar uma ferramenta autorizada, acompanhar a execução e
consultar o histórico.

No MVP não haverá fluxo de aprovação humana. As ferramentas disponíveis
no MVP devem ser restritas a operações de baixo risco (leitura,
consulta e rascunho), habilitadas explicitamente por agente. Ações
destrutivas ou com efeito externo irreversível ficam fora do MVP até a
entrega do Approval Center.

------------------------------------------------------------------------

## 11. Critérios de aceitação

### Agentes

-   Criar agente com instruções próprias.
-   Selecionar provedor e modelo.
-   Pausar e reativar.
-   Preservar configuração entre sessões.
-   Versionar alterações publicadas.

### Runtime

-   Executar tarefas assincronamente.
-   Permitir cancelamento.
-   Persistir estado e resultados.
-   Registrar ferramentas e modelo.
-   Aplicar timeout, limites e orçamento.
-   Recuperar execuções somente quando a operação for segura e
    idempotente.

### Multi-Agent

-   Delegar tarefa.
-   Registrar origem e destino do handoff.
-   Impedir ciclos e excesso de profundidade.
-   Respeitar orçamento global.
-   Consolidar resultados.

### Segurança

-   Impedir acesso a ferramentas não autorizadas.
-   Impedir acesso cruzado entre tenants.
-   Proteger credenciais.
-   Exigir aprovação para operações configuradas como críticas (após o
    MVP; no MVP, operações críticas não estão disponíveis).
-   Registrar ações sem expor segredos.

### FinOps

-   Registrar consumo disponível por execução.
-   Associar consumo ao agente e workspace.
-   Aplicar limites e alertas.
-   Impedir novas execuções quando a política de orçamento exigir
    bloqueio.

### Estratégia de testes

-   Unitários.
-   Integração.
-   Contratos de API e provedores.
-   E2E.
-   Carga.
-   Segurança.
-   Avaliação de agentes.
-   Resiliência e recuperação.

------------------------------------------------------------------------

## 12. Modelo comercial

Planos possíveis:

  -----------------------------------------------------------------------
  Plano                   Público                 Características
  ----------------------- ----------------------- -----------------------
  Free                    Individual              Limites reduzidos

  Pro                     Profissional            Mais agentes e
                                                  integrações

  Team                    Pequenas equipes        Colaboração

  Business                Empresas                Governança e auditoria

  Enterprise              Grandes empresas        SSO, self-hosted e
                                                  políticas avançadas
  -----------------------------------------------------------------------

Fontes de receita:

1.  Assinatura.
2.  Licenciamento empresarial.
3.  Hospedagem de agentes.
4.  Capacidade de execução.
5.  Armazenamento.
6.  Integrações empresariais.
7.  Marketplace.
8.  Serviços de implantação.

Recomendação inicial: BYOK para reduzir exposição financeira à
inferência. Custos de modelos devem ser transparentes e separados da
assinatura da plataforma.

------------------------------------------------------------------------

## 13. Diferenciais competitivos

-   LLM agnostic.
-   Execução local e cloud.
-   Multi-Agent.
-   Memória persistente.
-   Skills reutilizáveis.
-   Computer Use.
-   Approval Center.
-   Observabilidade de agentes.
-   FinOps.
-   Self-hosted.
-   Ecossistema MCP.
-   Avaliação mensurável.

O posicionamento recomendado é **Nexora --- AI Agent Platform**
(*Build. Connect. Automate.*): uma plataforma para criar, conectar,
orquestrar, gerenciar e governar equipes de agentes inteligentes.

------------------------------------------------------------------------

## 14. Decisões arquiteturais recomendadas

  Decisão               Recomendação
  --------------------- ------------------------------------------
  Arquitetura inicial   Modular monolith + Agent Engine separada
  Backend               Go
  Agent Engine          Python
  Frontend              React + TypeScript
  Mobile                Flutter
  Tempo real            SSE ou WebSocket
  Banco                 PostgreSQL
  Vetores               pgvector
  Cache                 Redis
  Mensageria            RabbitMQ
  Modelos               Adaptadores e OpenAI-compatible
  Orquestração          Runtime próprio; LangGraph opcional
  Ferramentas           MCP + adaptadores próprios
  Execução              Docker sandbox
  Observabilidade       OpenTelemetry
  Deploy                SaaS + Self-hosted

A entidade Agent deve ser independente do framework de orquestração.
LangGraph ou outro framework deve ser apenas um mecanismo substituível
de execução.

------------------------------------------------------------------------

## 15. Implantação e infraestrutura inicial

Ambientes:

``` text
Development -> Homologation -> Production
```

Infraestrutura inicial sugerida:

-   VPS 1: aplicações.
-   VPS 2: PostgreSQL.
-   VPS 3: homologação.
-   Object Storage: Garage ou S3 compatível.
-   Redis: cache e coordenação.
-   RabbitMQ: processamento assíncrono.
-   Docker: containers.
-   GitHub Actions: CI/CD.

A separação é um ponto de partida; dimensionamento, alta
disponibilidade, backup, recuperação de desastre e isolamento de
workloads devem ser definidos conforme carga e criticidade.

------------------------------------------------------------------------

## 16. Riscos e decisões pendentes

Antes da implementação, validar:

1.  Nome definitivo e identidade do produto.
2.  SaaS, self-hosted ou ambos no lançamento.
3.  Primeiro público-alvo: individual, equipes ou empresas.
4.  Provedores obrigatórios no MVP.
5.  Política de BYOK.
6.  Frameworks permitidos na primeira versão.
7.  Estratégia de sandbox e isolamento.
8.  Retenção e localização de dados.
9.  Limites de execução e orçamento.
10. Integrações prioritárias.

### Riscos técnicos

  -----------------------------------------------------------------------
  Risco                               Mitigação
  ----------------------------------- -----------------------------------
  Prompt injection                    Separação de instruções/dados,
                                      políticas e validação

  Vazamento entre tenants             Isolamento, RLS e testes de
                                      autorização

  Custo imprevisível                  Orçamentos, quotas e kill switch

  Loop de agentes                     Limites de profundidade, iterações
                                      e orçamento

  Falha de provedor                   Timeout, circuit breaker e fallback

  Execução perigosa                   Sandbox e políticas de ferramentas

  Memória incorreta                   Proveniência, expiração e revisão

  Workflows presos                    Checkpoints, timeout e recuperação

  Credenciais expostas                Vault e redaction

  Dependência de framework            Contratos próprios e adapters
  -----------------------------------------------------------------------

------------------------------------------------------------------------

## 17. Referências de produto e licenciamento

Produtos utilizados como referência conceitual:

-   Grok Bot: https://grok.com/product/bot
-   OpenBot: https://openbot.run/pt

As referências servem para análise de funcionalidades e posicionamento.
A implementação deve ter código, arquitetura, identidade visual e
experiência próprias.

Antes de reutilizar código, assets, documentação ou componentes de
terceiros, verificar a licença e os direitos de uso comercial. A licença
do OpenBot deve ser analisada diretamente no repositório e na
documentação oficial antes de qualquer reutilização.

------------------------------------------------------------------------

## 18. Próxima etapa recomendada

A primeira especificação técnica detalhada a produzir após este
documento é a do **Agent Engine**, incluindo:

-   Contratos de domínio.
-   Máquina de estados.
-   Protocolo de execução.
-   Abstração de provedores.
-   Tool calling.
-   Context builder.
-   Memória.
-   Checkpoints.
-   Políticas de segurança.
-   Orçamento e cancelamento.
-   Testes de avaliação.

A especificação está em
[agent-engine-especificacao.md](agent-engine-especificacao.md).

Essa camada é o núcleo do produto. Sua independência de LLM e de
framework de orquestração permitirá evoluir a plataforma sem reconstruir
os agentes.
