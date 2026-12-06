# 智能 LLM 推理网关与多模型自适应路由平台

> AI Infra 面试级项目 | Go + Python + gRPC + Milvus + K8s | 20 项技术栈 | 20 个单元测试

---

## 一句话介绍

一个企业级多模型推理网关——统一接入 OpenAI/DeepSeek/智谱，智能路由选择最优模型，语义缓存避免重复推理，质量评估自动拦截劣质回复，Stripe 同款两阶段计费，部署在 K8s 上实现自动扩缩。

---

## 解决了什么问题

企业内部多个团队调用 LLM 时面临三个痛点：

| 痛点 | 现状 | 方案 | 效果 |
|------|------|---------|:----:|
| **接入混乱** | 每个团队各自对接不同模型，重复造轮子 | 统一 API 网关，多 Provider 适配器模式 | 零重复 |
| **成本失控** | 所有请求都用最贵的模型 | 智能路由 Agent + 语义缓存 | 成本 ↓40% |
| **重复推理** | 相似问题每次都调 LLM | Milvus 向量检索 + 两阶段缓存验证 | 命中率 ≥15% |

---

## 核心亮点

```
🎯 智能路由    — LangGraph Agent 四维度分析问题复杂度，多因子加权选最优模型
💾 语义缓存    — API first Embedding (text-embedding-3-small) + Milvus HNSW 检索 + 两阶段验证
✅ 质量评估    — LLM-as-Judge 四维度评分，不合格自动换模型重试（yaml 驱动升级链）
🔌 多模型接入   — 一家一适配器，OpenAI/DeepSeek/智谱 即插即用
⚡ 流式对话    — SSE 逐字推送，http.Flusher + X-Accel-Buffering 绕过 nginx 缓冲
💰 企业级计费   — Stripe 同款 PreAuth + Settlement 两阶段模式
🔄 异步任务    — RabbitMQ 解耦长推理，Worker 消费 + 死信队列兜底
🛡️ 三级降级    — L1同级平替 → L2 AI路由 → L3紧急兜底，只要有一个可用模型就不会 503
🔧 熔断降级    — 三状态机 Closed→Open→HalfOpen，Provider 故障自动切换
☸️ 云原生      — K8s + HPA + StatefulSet + Helm 一键部署
```

---

## 请求处理流水线

```
POST /api/v1/chat  {"model":"gpt-4o", "messages":[...]}

  ┌─ 中间件层 ──────────────────────────────┐
  │  ① Auth 中间件  → JWT 解析, user_id 注入 │
  │  ② RateLimit 中间件 → API/用户/模型三级   │
  └──────────────────────────────────────────┘
                    │
  ┌─ ① 鉴权 ───────────────────────────────┐
  │  双重校验: 中间件解 JWT + 业务层查 API Key  │
  └──────────────────────────────────────────┘
                    │
  ┌─ ② 语义缓存 ───────────────────────────┐
  │  Embedding → Milvus → 两阶段验证          │
  │  命中 → 直接返回 (0 Token, 0 LLM 费用)    │
  └──────────────────────────────────────────┘
                    │
  ┌─ ③ 模型选择 ───────────────────────────┐
  │  auto → Router Agent / 指定 → 正常       │
  │  熔断 → L1 同级平替 → L2 AI 路由 → L3 兜底 │
  └──────────────────────────────────────────┘
                    │
  ┌─ ④ 预授权 (PreAuth) ───────────────────┐
  │  tiktoken 精确计数 → 估费 → 余额检查       │
  └──────────────────────────────────────────┘
                    │
  ┌─ ⑤ LLM 调用 + 评估 + 重试 ──────────────┐
  │  调模型 → 四维评分 → pass/retry/reject    │
  │  retry → yaml retry_model 换模型重试      │
  └──────────────────────────────────────────┘
                    │
  ┌─ ⑥ 结算 + 审计 + 异步存缓存 ────────────┐
  │  Settlement 精确扣费 + goroutine 异步写    │
  └──────────────────────────────────────────┘
```

---

## 技术架构

```
                        用户请求
                           │
                           ▼
┌──────────────────────────────────────────────────────────┐
│              Go API Gateway (go-zero) :8888               │
│                                                          │
│  中间件链: Auth(JWT) → RateLimit(API/用户/模型)            │
│                                                          │
│  ChatLogic 流水线:                                        │
│  鉴权 → 缓存 → 模型选择 → PreAuth → LLM+评估+重试 → 结算    │
└─────────────────────────┬────────────────────────────────┘
                          │ gRPC (Protobuf)
                          ▼
┌──────────────────────────────────────────────────────────┐
│          Python Agent 智能集群 (LangGraph) :50051         │
│                                                          │
│  ┌───────────────┐ ┌──────────────┐ ┌──────────────────┐ │
│  │ 路由 Agent     │ │ 缓存 Agent   │ │ 评估 Agent       │ │
│  │ 复杂度→选模型  │ │ Embedding    │ │ 安全性/准确性    │ │
│  │ 3 节点状态图   │ │ →Milvus→验证 │ │ /相关性/格式     │ │
│  └───────────────┘ └──────┬───────┘ └──────────────────┘ │
└───────────────────────────┼──────────────────────────────┘
                            │
          ┌─────────────────┼─────────────────┐
          ▼                 ▼                 ▼
    ┌──────────┐    ┌──────────┐      ┌──────────┐
    │  Milvus  │    │  Redis   │      │ RabbitMQ │
    │ 向量缓存  │    │ 限流/锁   │      │ 异步任务  │
    └──────────┘    └──────────┘      └──────────┘
          │                                │
          ▼                                ▼
    ┌──────────┐                    ┌──────────┐
    │  MySQL   │                    │ Worker   │
    │ 5 张表    │                    │ 消费队列  │
    └──────────┘                    └──────────┘
```

---

## 技术栈（20 项）

| 层次 | 技术 |
|------|------|
| 语言 | Go 1.26, Python 3.13 |
| Web 框架 | go-zero, GORM |
| AI 框架 | LangGraph, LangChain, OpenAI API |
| 通信 | gRPC + Protobuf |
| 数据库 | MySQL |
| 缓存 | Redis (滑动窗口限流 / 分布式锁) |
| 向量库 | Milvus (HNSW 索引, COSINE 相似度) |
| 向量化 | text-embedding-3-small (API first) + BGE-large-zh (兜底) |
| 消息队列 | RabbitMQ (异步任务 / 死信队列) |
| 容器 | Docker + Docker Compose |
| 编排 | Kubernetes (Deployment / StatefulSet / HPA) |
| 部署 | Helm Charts |
| 鉴权 | JWT + RBAC (用户/管理员 双角色) |

---

## 关键数据

| 指标 | 数值 |
|------|-----:|
| **总代码量** | ~6500 行（Go ~3800 + Python ~2200 + 测试 ~500） |
| **API 接口** | 11 个 REST 端点 + 3 个 gRPC Service |
| **数据库表** | 5 张（users / api_keys / token_usage / async_tasks / audit_logs） |
| **单元测试** | 20 个（billing / circuitbreaker / pricing） |
| **K8s 资源** | 17 个（4 Deployment+HPA + StatefulSet+Service） |
| **Helm 参数** | 100+ 可配置参数 |

### 核心路径性能基准

| 操作 | 耗时 | 说明 |
|------|------|------|
| 熔断器 Allow | **20 ns** | 纯内存，对延迟零影响 |
| Settlement 结算 | **1.3 µs** | 对比 Stripe API 调用的 50ms |
| 降级候选查找 | **425 ns** | L1 降级的全部开销 |
| PreAuth 预授权 | **24.8 µs** | 含 tiktoken 精确计数 |

---

## 项目结构

```
go_python/
├── gateway/                    # Go API 网关
│   ├── gateway.go              # 入口，go-zero 启动
│   ├── etc/gateway.yaml        # 配置文件（go-zero 规范）
│   ├── internal/
│   │   ├── config/config.go    # 配置结构体
│   │   ├── handler/routes.go   # 路由注册 + 中间件链
│   │   ├── logic/chat/         # 核心业务逻辑
│   │   │   └── chatLogic.go    # 企业级流水线（680 行）
│   │   ├── middleware/         # 鉴权 / 限流 / RBAC
│   │   ├── svc/                # 服务容器
│   │   └── types/              # HTTP 类型定义
│   ├── pkg/
│   │   ├── billing/            # 计费引擎 + 测试
│   │   ├── circuitbreaker/     # 熔断器 + 测试
│   │   ├── pricing/            # 定价索引 + 测试
│   │   ├── ratelimit/          # 滑动窗口限流
│   │   └── tokenizer/          # Token 计数
│   ├── provider/               # OpenAI/DeepSeek/智谱 适配器
│   ├── grpcclient/             # 企业级 gRPC 客户端（拦截器+keepalive）
│   └── proto/                  # Protobuf 生成代码
│
├── agent/                      # Python Agent
│   ├── main.py                 # 入口
│   ├── config.py               # 统一配置（所有环境变量集中管理）
│   ├── .env.example            # 环境变量模板
│   ├── agents/                 # 三个 LangGraph Agent
│   │   ├── router_agent.py     # 智能路由
│   │   ├── cache_agent.py      # 语义缓存
│   │   └── evaluator_agent.py  # 质量评估
│   ├── embedding/              # 向量化（API first + BGE 兜底）
│   └── services/               # gRPC Server + RabbitMQ
│
├── proto/                      # .proto 源文件
├── deploy/                     # Docker + K8s + Helm
├── config/                     #（已清空，配置在 gateway/etc/）
├── scripts/                    # gen_proto.sh + init_db.sql
└── 文档/
    ├── README.md               # 本文
    ├── ONBOARDING.md           # 从零吃透项目
    ├── TECHNICAL_WHITEPAPER.md # 技术白皮书
    ├── AGENT_STATE_DIAGRAMS.md # 三个 Agent 的 Mermaid 状态图
    ├── INTERVIEW_PREP.md       # 面试问答
    └── PITFALLS.md             # 踩坑记录
```

---

## 一分钟快速开始

```bash
# 1. 启动中间件
docker compose -f deploy/docker/docker-compose.yml up -d

# 2. 配置环境变量
cp agent/.env.example agent/.env
# 编辑 agent/.env，填入 API Key:
#   DEEPSEEK_API_KEY=sk-xxx
#   或 EMBEDDING_API_KEY=sk-xxx (语义缓存向量化)

# 3. 启动 Go 网关
cd gateway && go run gateway.go

# 4. 启动 Python Agent（另一个终端）
cd agent && python main.py

# 5. 测试
# 注册
curl -X POST http://localhost:8888/api/v1/register \
  -H "Content-Type: application/json" \
  -d '{"email":"test@qq.com","password":"123456","code":"123456"}'

# 对话
curl -X POST http://localhost:8888/api/v1/chat \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"model":"deepseek-chat","messages":[{"role":"user","content":"你好"}],"stream":false}'

# 自动路由
curl -X POST http://localhost:8888/api/v1/chat \
  -H "Authorization: Bearer <token>" \
  -H "Content-Type: application/json" \
  -d '{"model":"auto","messages":[{"role":"user","content":"用Python写快速排序"}],"stream":false}'
```

生产部署：

```bash
helm install llm-gateway deploy/helm/llm-gateway \
  --set gateway.replicas=5 \
  --set secrets.deepseekApiKey=sk-xxx
```

---

## 与同类项目的区别

| | 常见项目 | 这个项目 |
|------|---------|---------|
| 架构 | 单体应用 / 简单代理 | Go 数据面 + Python 控制面 微服务 |
| LLM 调用 | 直接调 API | 智能路由 + 语义缓存 + 质量评估 + 自动重试 |
| 通信 | 仅 HTTP | REST + gRPC 混合，Protobuf 强类型契约 |
| 计费 | 无 / 简单调用计数 | Stripe 同款 PreAuth + Settlement 两阶段 |
| 故障处理 | try-catch | 三级递进降级 + 熔断三状态机 + 跨厂商切换 |
| 中间件 | 仅 MySQL | MySQL + Redis + RabbitMQ + Milvus 四件套 |
| 配置 | 硬编码 | 全 yaml 驱动，运维改配置不碰代码 |
| 部署 | 仅本地运行 | Docker Compose + K8s + Helm + 单元测试 |

---

> 📌 项目根目录: `D:/Desktop/go_python/`  
> 📌 配套文档: `ONBOARDING.md` | `INTERVIEW_PREP.md` | `TECHNICAL_WHITEPAPER.md` | `AGENT_STATE_DIAGRAMS.md` | `PITFALLS.md` | `DEPLOYMENT.md`  
> 📌 单元测试: `go test ./pkg/billing/ ./pkg/circuitbreaker/ ./pkg/pricing/`