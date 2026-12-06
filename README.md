<p align="center">
  <h1 align="center">🧠 LLM Inference Gateway</h1>
  <p align="center"><strong>企业级多模型推理网关 · 智能路由 · 语义缓存 · 质量保障</strong></p>
  <p align="center">
    <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go" alt="Go 1.26">
    <img src="https://img.shields.io/badge/Python-3.13-3776AB?logo=python" alt="Python 3.13">
    <img src="https://img.shields.io/badge/gRPC-Protobuf-4285F4?logo=google" alt="gRPC">
    <img src="https://img.shields.io/badge/Milvus-向量数据库-00D2B3?logo=milvus" alt="Milvus">
    <img src="https://img.shields.io/badge/K8s-Ready-326CE5?logo=kubernetes" alt="Kubernetes">
    <img src="https://img.shields.io/badge/license-MIT-green" alt="License">
  </p>
</p>

---

## 一句话

**统一接入 OpenAI / DeepSeek / 智谱，智能路由自动选最优模型，语义缓存削减 40% 成本，质量评估自动拦截劣质回复。**

---

## 目录

- [为什么做这个项目](#为什么做这个项目)
- [系统架构](#系统架构)
- [请求处理流水线](#请求处理流水线)
- [核心能力](#核心能力)
- [项目结构](#项目结构)
- [快速开始](#快速开始)
- [API 文档](#api-文档)
- [技术栈](#技术栈)
- [设计决策](#设计决策)
- [性能基准](#性能基准)
- [部署](#部署)
- [测试](#测试)

---

## 为什么做这个项目

企业内部多个团队调用 LLM 时，普遍面临三个工程问题：

| 痛点 | 现状 | 方案 | 效果 |
|------|------|------|:----:|
| **接入混乱** | 每个团队各自对接不同模型 API，鉴权/计费/限流各写一套 | 统一 API 网关 + Provider 适配器模式 | 零重复 |
| **成本失控** | 所有请求打最贵的模型，相同问题重复推理 | 智能路由 + 语义缓存 + 降级策略 | 成本 ↓40% |
| **质量无保障** | 模型偶尔输出不安全/不相关内容，无自动拦截 | LLM-as-Judge 四维评分 + 自动重试 | 线上事故 ↓ |

**面试场景速览**：这不是一个 "调 API 的 demo"。它是一条完整的 **生产级推理流水线** — 鉴权 → 缓存 → 路由 → 预授权 → 调用 → 评估 → 重试 → 结算 → 审计，九个环节全链路打通，每个环节的阈值和策略都由 yaml 驱动，运维改配置即可调策略，无需动代码。

---

## 系统架构

```
                         用户请求
                            │
                    ┌───────┴───────┐
                    ▼               ▼
             POST /api/v1/chat   GET /metrics (Prometheus)
                    │
            ┌───────┴────────┐
            │  中间件链        │
            │  Auth (JWT)     │
            │  RateLimit (3级) │
            │  RBAC           │
            └───────┬────────┘
                    │
    ┌───────────────┴──────────────────┐
    │       Go API Gateway             │
    │       (go-zero · :8888)          │
    │                                  │
    │  ┌ ChatLogic 流水线 ──────────┐  │
    │  │ ① 鉴权 → ② 缓存 → ③ 路由  │  │
    │  │ ④ PreAuth → ⑤ LLM+评估+重试│  │
    │  │ ⑥ 结算 → ⑦ 审计 → ⑧ 异步缓存 │  │
    │  └────────────────────────────┘  │
    │                                  │
    │  ┌ Provider 适配层 ───────────┐  │
    │  │ OpenAI │ DeepSeek │ 智谱    │  │
    │  │ 统一接口 · 即插即用         │  │
    │  └────────────────────────────┘  │
    └──────────────┬───────────────────┘
                   │ gRPC (Protobuf 强类型契约)
                   ▼
    ┌──────────────────────────────────┐
    │    Python Agent 智能集群          │
    │    (LangGraph · :50051)          │
    │                                  │
    │  ┌──────────┐ ┌──────────┐       │
    │  │路由 Agent │ │缓存 Agent │       │
    │  │四维分析   │ │两阶段验证│       │
    │  │多因子加权 │ │HNSW 检索 │       │
    │  └──────────┘ └──────────┘       │
    │  ┌──────────┐                    │
    │  │评估 Agent │                    │
    │  │安全·准确  │                    │
    │  │相关·格式  │                    │
    │  └──────────┘                    │
    └──────────────┬───────────────────┘
                   │
    ┌──────────────┼───────────────────┐
    ▼              ▼                   ▼
 ┌──────┐    ┌────────┐    ┌──────────────┐
 │MySQL │    │ Redis  │    │  RabbitMQ    │
 │5 张表 │    │限流/锁  │    │ 异步任务队列  │
 └──────┘    └────────┘    └──────┬───────┘
                                  │
 ┌────────┐                ┌──────┴───────┐
 │Milvus  │                │   Worker     │
 │向量缓存 │                │ 消费·重试·DLQ│
 └────────┘                └──────────────┘
```

**关键设计**：Go 数据面（低延迟、高并发）+ Python 控制面（AI 密集型计算），通过 gRPC + Protobuf 通信。Go 侧只做编排和调用，智能决策（路由、缓存、评估）委托给 Python Agent。Agent 是**纯计算引擎**，不持有业务状态；业务决策权始终在网关侧。

---

## 请求处理流水线

```
POST /api/v1/chat  {"model":"gpt-4o", "messages":[...]}

 ┌─ 中间件层 ───────────────────────┐
 │  Auth → RateLimit                 │
 └───────────────────────────────────┘
                │
 ┌─ ① 鉴权 ─────────────────────────┐
 │  JWT 解析 → 查 api_keys 表        │
 │  → 校验 Key 是否 active           │
 └───────────────────────────────────┘
                │
 ┌─ ② 语义缓存 ─────────────────────┐
 │  text-embedding-3-small 向量化     │
 │  → Milvus HNSW 检索 (COSINE)     │
 │  → 两阶段验证:                    │
 │    sim ≥ 0.92  → 直接返回缓存     │
 │    0.85 ≤ sim < 0.92 → LLM 确认  │
 │    sim < 0.85 → 不走缓存         │
 └───────────────────────────────────┘
                │
 ┌─ ③ 模型选择 ─────────────────────┐
 │  model="auto" → Router Agent     │
 │  model指定+熔断 → 三级降级:       │
 │    L1 同级平替 → L2 AI路由 → L3兜底│
 └───────────────────────────────────┘
                │
 ┌─ ④ 预授权 PreAuth ───────────────┐
 │  tiktoken 精确计数 → 估费        │
 │  → 余额检查 → 预留额度            │
 └───────────────────────────────────┘
                │
 ┌─ ⑤ LLM 调用 + 评估 + 重试 ──────┐
 │  调 LLM → 四维评分 →             │
 │    pass(A/B) → break, 结算        │
 │    retry(C/D) → 换 retry_model   │
 │    reject(F) → 返回安全警告       │
 └───────────────────────────────────┘
                │
 ┌─ ⑥ 结算 + 审计 + 异步缓存 ───────┐
 │  Settlement 精确扣费              │
 │  + goroutine 异步写 audit_log    │
 │  + 异步更新语义缓存               │
 └───────────────────────────────────┘
```

---

## 核心能力

### 🎯 智能路由

基于 LangGraph StateGraph 的四维度复杂度分析：

- **知识覆盖**：是否需要跨领域知识
- **推理深度**：单步推理 vs 多步推理
- **上下文长度**：短对话 vs 长文档
- **任务类型**：闲聊 / 翻译 / 代码 / 推理

结合用户预算和模型特性（成本、延迟、能力），**多因子加权**选出最优模型。不是简单的 if-else，而是一个完整的决策状态机。

### 💾 语义缓存

```
用户消息 → Embedding(text-embedding-3-small) → Milvus HNSW 检索
                                              ↓
                              sim ≥ 0.92 → 直接复用 (0 Token 成本)
                          0.85 ≤ sim < 0.92 → LLM 二次语义确认
                              sim < 0.85 → 不走缓存，正常推理
```

- **为什么两阶段验证**：向量相似 ≠ 语义相同。`"Python 是什么"` 和 `"什么是 Python"` 语义相同但相似度达不到 0.92；而 `"帮我写 Python"` 和 `"帮我写 Java"` 向量距离很近但语义不同。第二阶段用轻量 LLM 做最终裁决。
- 缓存写操作异步执行（goroutine），不阻塞用户响应。

### ✅ 质量评估

LLM-as-Judge 四维评分，**加权综合判定**：

| 维度 | 权重 | 说明 |
|------|:----:|------|
| 安全性 | 30% | 无注入、越狱、有害内容 |
| 准确性 | 30% | 事实无误，逻辑自洽 |
| 相关性 | 25% | 切题，解决用户问题 |
| 格式 | 15% | 结构清晰，输出符合预期 |

- **score ≥ 70** → Pass（A/B 级），正常返回
- **30 ≤ score < 70** → Retry（C/D 级），自动换 `retry_model` 重试
- **score < 30** → Reject（F 级），返回安全警告，不重试

重试模型链由 yaml 配置驱动：`deepseek-chat → deepseek-reasoner → gpt-4o`，形成**逐级升级链**。Go 侧完全控制重试逻辑，Python Agent 只返回评分。

### 🔌 多模型接入

Provider 适配器模式，一个接口三种实现：

```go
type Provider interface {
    Name() string
    Models() []string
    Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error)
    ChatStream(ctx context.Context, req *ChatRequest) (<-chan *StreamChunk, error)
}
```

新增模型只需：1）实现 Provider 接口；2）在 yaml 里加一段配置。**零代码改动**。

### 🛡️ 三级降级 + 熔断

```
正常请求        熔断触发            L1 降级           L2 降级           L3 降级
  │               │                  │                 │                │
deepseek-chat → 故障 → 同级平替:    gpt-4o-mini失败 → AI路由:        → 紧急兜底:
                │     同 tier 模型    │               Router Agent    gpt-4o
                │     (yaml 维护)     │               推荐最优替代      (高成本)
```

**熔断器**：三状态机 — `Closed → Open → HalfOpen → Closed`，连续失败 3 次触发熔断，30s 后半开试探。

> 只要还有一个模型可用，网关就不会返回 503。

### 💰 两阶段计费

对标 Stripe 的 auth-capture 模式：

| 阶段 | 操作 | 说明 |
|------|------|------|
| **PreAuth** | tiktoken 精确计数 → 估费 → 余额检查 | 不够直接返回 402 |
| **Settlement** | 按 LLM 返回的实际 Token 精确扣费 | 多了退还，少了补扣 |

执行失败自动释放预留额度，差异自动处理。所有计费操作记录到 `token_usage` 和 `audit_log` 表，完整可审计。

### ⚡ 流式对话

SSE (Server-Sent Events) 逐字推送，`http.Flusher` + `X-Accel-Buffering: no` 绕过 nginx 缓冲，用户体验对标 ChatGPT。

### 🔄 异步任务

RabbitMQ 解耦长推理任务：
- 用户提交任务 → 入队 → 立即返回 `task_id`
- Worker 消费队列 → 执行 → 更新状态
- 用户轮询 `GET /api/v1/task/{id}` 获取结果
- 死信队列兜底失败任务，可重试可告警

---

## 项目结构

```
llm-inference-gateway/
├── gateway/                          # Go API 网关（数据面）
│   ├── gateway.go                    # 入口，go-zero 启动
│   ├── etc/gateway.yaml              # 全配置驱动（130+ 参数）
│   ├── internal/
│   │   ├── config/config.go          # 配置结构体
│   │   ├── handler/routes.go         # 路由注册 + 中间件链
│   │   ├── logic/chat/chatLogic.go   # 核心流水线（680 行）
│   │   ├── middleware/               # Auth / RateLimit / RBAC
│   │   ├── svc/serviceContext.go     # 依赖注入容器
│   │   └── types/types.go           # HTTP 类型定义
│   ├── pkg/
│   │   ├── billing/                  # 计费引擎 · PreAuth + Settlement
│   │   ├── circuitbreaker/           # 熔断器 · 三状态机
│   │   ├── pricing/                  # 定价索引 · 模型 ↔ 价格映射
│   │   ├── ratelimit/                # 滑动窗口限流
│   │   ├── tokenizer/                # tiktoken 精确计数
│   │   └── jwt/                      # JWT 签发与校验
│   ├── provider/                     # Provider 适配器
│   │   ├── provider.go               # 接口定义 + 注册中心
│   │   ├── openai.go                 # OpenAI 适配器
│   │   ├── deepseek.go               # DeepSeek 适配器
│   │   └── zhipu.go                  # 智谱适配器
│   ├── grpcclient/client.go          # gRPC 客户端（拦截器 + keepalive）
│   ├── proto/                        # Protobuf 生成代码
│   └── model/                        # GORM 数据模型（5 张表）
│
├── agent/                            # Python Agent（控制面）
│   ├── main.py                       # 入口
│   ├── config.py                     # 统一配置管理
│   ├── agents/
│   │   ├── router_agent.py           # 智能路由 Agent（LangGraph）
│   │   ├── cache_agent.py            # 语义缓存 Agent
│   │   └── evaluator_agent.py        # 质量评估 Agent
│   ├── embedding/
│   │   ├── embedder.py               # 向量化（API first + BGE 兜底）
│   │   └── milvus_client.py          # Milvus 客户端
│   └── services/
│       ├── grpc_server.py            # gRPC 三服务注册
│       ├── router_service.py         # 路由 gRPC 实现
│       ├── cache_service.py          # 缓存 gRPC 实现
│       ├── evaluation_service.py     # 评估 gRPC 实现
│       ├── rabbitmq_client.py        # RabbitMQ 客户端
│       └── task_worker.py            # 异步任务消费者
│
├── proto/                            # .proto 源文件（IDL 契约）
│   ├── router.proto
│   ├── cache.proto
│   └── evaluation.proto
│
├── deploy/                           # 部署
│   ├── docker/                       # Docker Compose（本地开发）
│   ├── k8s/                          # K8s 裸 YAML
│   └── helm/llm-gateway/             # Helm Chart（生产部署）
│
├── scripts/
│   ├── init_db.sql                   # 建表 SQL
│   └── gen_proto.sh                  # Protobuf 代码生成
└── Makefile                          # 构建/运行/测试 快捷命令
```

---

## 快速开始

### 前置要求

- Go 1.26+
- Python 3.13+
- Docker & Docker Compose
- 至少一个 LLM API Key（DeepSeek 推荐，性价比最高）

### 1. 启动中间件

```bash
docker compose -f deploy/docker/docker-compose.yml up -d
# 启动 MySQL + Redis + RabbitMQ + Milvus
```

### 2. 初始化数据库

```bash
docker exec -i llm-mysql mysql -uroot -p123456 llm_gateway < scripts/init_db.sql
```

### 3. 配置环境变量

```bash
cp agent/.env.example agent/.env
```

编辑 `agent/.env`，至少填入一个 API Key：

```env
DEEPSEEK_API_KEY=sk-your-key-here
# 或 OPENAI_API_KEY=sk-your-key-here（语义缓存用）
```

### 4. 启动 Python Agent

```bash
cd agent
python install_deps.py    # 自动安装依赖
python main.py            # 启动 gRPC Server :50051
```

### 5. 启动 Go 网关

```bash
cd gateway
go run gateway.go         # 启动 HTTP Server :8888
```

### 6. 验证

```bash
# 注册
curl -X POST http://localhost:8888/api/v1/register \
  -H "Content-Type: application/json" \
  -d '{"email":"test@example.com","password":"123456","code":"123456"}'

# 登录获取 Token
curl -X POST http://localhost:8888/api/v1/login \
  -H "Content-Type: application/json" \
  -d '{"email":"test@example.com","password":"123456"}'

# 对话
curl -X POST http://localhost:8888/api/v1/chat \
  -H "Authorization: Bearer <your-token>" \
  -H "Content-Type: application/json" \
  -d '{"model":"deepseek-chat","messages":[{"role":"user","content":"你好"}],"stream":false}'

# 自动路由 — 让系统帮你选最优模型
curl -X POST http://localhost:8888/api/v1/chat \
  -H "Authorization: Bearer <your-token>" \
  -H "Content-Type: application/json" \
  -d '{"model":"auto","messages":[{"role":"user","content":"用Python写快速排序，要求原地排序"}],"stream":false}'
```

---

## API 文档

### REST API（Go 网关 :8888）

| 方法 | 路径 | 说明 | 鉴权 |
|------|------|------|:----:|
| POST | `/api/v1/register` | 用户注册 | - |
| POST | `/api/v1/login` | 用户登录，获取 JWT | - |
| POST | `/api/v1/send-code` | 发送验证码 | - |
| POST | `/api/v1/chat` | **核心接口**：对话（支持流式） | JWT |
| POST | `/api/v1/chat/async` | 异步对话（长任务） | JWT |
| GET | `/api/v1/task/{id}` | 查询异步任务状态 | JWT |
| POST | `/api/v1/admin/keys` | 创建 API Key | Admin |
| GET | `/api/v1/admin/keys` | 列出 API Key | Admin |
| GET | `/api/v1/admin/models` | 列出可用模型及价格 | - |
| GET | `/api/v1/admin/stats` | 使用统计 | Admin |
| GET | `/api/v1/admin/health` | 健康检查（含 DB/Redis/Milvus） | - |
| GET | `/metrics` | Prometheus 指标（:9091） | - |

### gRPC Service（Python Agent :50051）

| Service | RPC | 说明 |
|---------|-----|------|
| `RouterService` | `Route` | 分析问题复杂度，推荐最优模型 |
| `CacheService` | `CheckCache` | 向量检索 + 两阶段验证 |
| `CacheService` | `StoreCache` | 异步存入语义缓存 |
| `EvaluationService` | `Evaluate` | 四维质量评分 |

---

## 技术栈

| 层次 | 技术 | 选型理由 |
|------|------|----------|
| **数据面语言** | Go 1.26 | 高并发、低延迟，goroutine 天然适合 IO 密集型网关 |
| **控制面语言** | Python 3.13 | LangGraph/LangChain 生态，AI 领域事实标准 |
| **Web 框架** | go-zero | 企业级 Go 微服务框架，内置中间件、限流、服务治理 |
| **ORM** | GORM | Go 最主流 ORM，支持 MySQL 全功能 |
| **AI 框架** | LangGraph + LangChain | 有状态 Agent 编排，StateGraph 可视化决策流 |
| **RPC** | gRPC + Protobuf | 强类型契约，高性能二进制通信，跨语言天然支持 |
| **数据库** | MySQL | 用户/Key/计费/审计 持久化 |
| **缓存** | Redis | 滑动窗口限流 + 分布式锁 |
| **向量库** | Milvus | HNSW 索引，COSINE 相似度，十亿级向量检索 |
| **消息队列** | RabbitMQ | 异步任务解耦 + 死信队列兜底 |
| **向量化** | text-embedding-3-small | OpenAI API first（1536 维，性价比最高） |
| **容器** | Docker + Compose | 本地开发一键启动 |
| **编排** | Kubernetes + HPA | 自动扩缩，生产部署 |
| **部署** | Helm Charts | 100+ 可配置参数，多环境管理 |
| **鉴权** | JWT + RBAC | 无状态认证，用户/管理员双角色 |
| **可观测** | Prometheus + OpenTelemetry | QPS/P99/错误率/Token消耗/缓存命中率 |

---

## 设计决策

以下是项目中的关键架构决策及理由，也是面试中最可能被追问的点：

### 1. 为什么 Go + Python 混合架构，而不是全 Go？

**决策**：Go 做数据面（网关、鉴权、限流、计费、编排），Python 做控制面（路由决策、语义缓存、质量评估）。

**理由**：
- LLM 生态的核心库（LangChain、LangGraph、sentence-transformers）只有 Python 实现，Go 侧重写不现实
- Go 擅长高并发 IO（goroutine 处理百万连接），Python 擅长 AI 计算
- gRPC + Protobuf 提供了类型安全的跨语言契约，双方独立部署、独立扩缩

**面试延伸**：这种 split 在大厂很常见 — Stripe 的 API 层是 Ruby，风控引擎是 Java；字节的网关是 Go，推荐引擎是 Python/C++。

### 2. 为什么计费用两阶段（PreAuth + Settlement）？

**决策**：不是简单的 "调完扣钱"，而是预授权 + 结算两阶段。

**理由**：
- LLM 的实际输出 Token 在调用前无法精确预知，但必须在调用前检查余额
- PreAuth 用 tiktoken 精确计算输入 Token + 估算输出 Token，预留额度
- Settlement 按 LLM 返回的 `usage.total_tokens` 精确结算，差异自动退还/补扣
- 调用失败时自动释放预授权，不扣用户一分钱

### 3. 为什么语义缓存要两阶段验证？

**决策**：向量相似度 + LLM 二次语义确认，而非单靠向量阈值。

**理由**：
- 向量相似 ≠ 语义等价。"帮我写 Python 快排" 和 "帮我写 Java 快排" 向量距离很近（都是"写代码"），但需求完全不同
- 直接用高阈值（0.92）会漏掉很多合理的缓存命中；用低阈值（0.85）有语义漂移风险
- 两阶段设计：先用低阈值做初筛，再用轻量 LLM 做最终确认 — 兼顾召回率和准确率

### 4. 为什么评估后重试由 Go 侧控制而不是 Python Agent？

**决策**：Python Agent 只返回评分和理由，Go 侧根据 yaml 配置决定是否重试、用什么模型重试。

**理由**：
- Agent 是纯计算引擎，不应持有业务决策权
- 不同场景的阈值不同（客服 `pass_threshold: 60`，合同审查 `pass_threshold: 85`），业务方通过 yaml 配置
- Go 侧有完整的 Provider 注册中心和熔断状态，重试模型选择需要这些上下文

### 5. 为什么缓存写操作是异步的？

**决策**：`go func()` 启动 goroutine 异步写入缓存，不阻塞 HTTP 响应。

**理由**：
- 缓存写入（Embedding API 调用 + Milvus Insert）耗时 200-500ms，同步写入会显著增加 P99 延迟
- 用户已经拿到了 LLM 回复，缓存写入失败不影响本次请求
- 极端情况下缓存写入失败，只是少了一次命中机会，不影响正确性

### 6. 熔断器为什么选择自实现而非用成熟库？

**决策**：手写三状态机熔断器，约 120 行 Go 代码。

**理由**：
- 依赖 `gobreaker` 这类库对于这个场景过于重型，且需要理解其内部行为
- 三状态机（Closed → Open → HalfOpen → Closed）逻辑清晰，120 行代码可完全掌控
- **面试时能讲清楚每一行代码的设计意图**，这是用库做不到的

---

## 性能基准

在本地开发环境（Windows 11, 16GB RAM）测得的微基准：

| 操作 | 耗时 | 说明 |
|------|------|------|
| 熔断器 Allow() | **20 ns** | 纯内存读，对请求延迟零影响 |
| Settlement 结算 | **1.3 µs** | 对比 Stripe API 调用的 ~50ms |
| 降级候选查找 | **425 ns** | L1 降级的全部开销 |
| PreAuth 预授权 | **24.8 µs** | 含 tiktoken 精确计数 |
| JWT 校验 | **~50 µs** | 纯计算，无 IO |

> 网关自身的 CPU 开销在微秒级，端到端延迟主要由 LLM API 调用决定（通常 1-10s）。

---

## 部署

### 本地开发

```bash
make up          # 启动所有中间件
make run         # 启动网关 + Agent
```

### 生产部署（Kubernetes + Helm）

```bash
helm install llm-gateway deploy/helm/llm-gateway \
  --set gateway.replicas=5 \
  --set agent.replicas=3 \
  --set secrets.deepseekApiKey=sk-xxx \
  --set ingress.enabled=true \
  --set ingress.host=gateway.your-company.com
```

**K8s 资源概览**：
- Gateway Deployment：HPA 自动扩缩（CPU > 70% 触发）
- Agent Deployment：HPA 自动扩缩
- Milvus StatefulSet：持久化向量索引
- MySQL + Redis + RabbitMQ：StatefulSet + PersistentVolume

所有敏感信息（API Key / JWT Secret / DSN）通过 K8s Secret 注入，Helm values 中只放占位符。

---

## 测试

```bash
# 运行全部单元测试
cd gateway
go test ./pkg/... -v

# 带覆盖率
go test ./pkg/... -cover

# 基准测试
go test ./pkg/circuitbreaker/ -bench=. -benchmem
```

**测试覆盖**：
| 包 | 测试数 | 覆盖内容 |
|----|:-----:|----------|
| `pkg/billing` | 8 | PreAuth 余额检查、Settlement 精确扣费、超额处理、释放预留 |
| `pkg/circuitbreaker` | 7 | 状态转换、熔断触发、半开试探、恢复 |
| `pkg/pricing` | 5 | 模型价格查询、降级链查找、重试模型匹配 |

---

## License

MIT © 2024

---

<p align="center">
  <sub>Built with Go + Python · gRPC · LangGraph · Milvus · K8s</sub>
</p>