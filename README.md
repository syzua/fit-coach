# AI 健身教练 · fit-coach

记录训练重量，AI 智能体根据历史给出下次重量和饮食建议，再查健身知识库回答训练/饮食问题。Vue 3 移动端 H5 + Go(Gin) + MySQL + Redis + 大模型 API（OpenAI 兼容，DeepSeek / 通义均可）。

**没配大模型 Key 也能完整跑通**：数字由规则引擎算，回答走内置模板 + 确定性的本地工具编排；配上 `LLM_API_KEY` 后同一套接口切成真正的 Function Calling 智能体，数字不变、工具调用留痕不变。

## 项目亮点速览

> 一个「AI 应用工程」而非「模型调参」的完整项目：规则引擎管数字、大模型管编排与解释、评测守住质量红线。

- 🎯 **数字不由大模型算** —— 渐进超负荷（下次重量）、Mifflin-St Jeor（每日营养）全由本地规则引擎确定性产出，模型 prompt 写死「引用数字必须与工具返回一致，不许重算」，从根上杜绝幻觉数字。
- 🤖 **Function Calling 智能体** —— 4 个工具（训练历史 / 下次重量 / 每日营养 / 知识库检索），模型自主编排、同一轮并行调工具，SSE 流式输出工具步骤 + 正文 + `[1][2]` 引用；无 key 时自动降级为确定性本地编排，接口行为不变。
- 🔍 **RAG 混合检索 + 拒答门控** —— 0.6 向量 + 0.4 关键词融合排序，停用词/疑问词过滤，关键词覆盖 ≥ 0.22 或余弦 ≥ 0.35 双门控拒答；40 条评测集 **Recall@1 = 100%、MRR = 1.000、负样本拒答率 = 100%**。
- 🧠 **多轮会话持久化** —— 对话落库为「会话 + 消息」，刷新/换设备可续；智能体 AgentRun 全程留痕（工具步骤 / 引用 / token / 耗时）。
- 📊 **可回归的质量评测** —— 检索评测（`cmd/eval`）+ LLM 生成质量评测（`cmd/llmeval`，数字一致性 + 拒答），DeepSeek 实测 **5/5 通过**；接口冒烟 **104 项断言全过**。
- ⚙️ **工程化程度** —— Go(Gin) 分层 + GORM 双驱动（MySQL/SQLite）+ Redis/内存双实现 + Docker Compose + 单测；`go:embed` 内嵌知识库，`zero-dependency` 本地哈希向量兜底，可切通义 `text-embedding-v3` 真向量。

**技术栈**：`Vue 3` · `Go (Gin)` · `GORM` · `MySQL/SQLite` · `Redis` · `DeepSeek/通义`（OpenAI 兼容）· `SSE` · `Function Calling` · `RAG`

## 界面速览

「问教练」页：一句话提问 → 智能体自主调工具（算下次重量 + 检索知识库）→ 流式回答带 `[1][2]` 引用。

![问教练页](docs/coach.png)

## 功能

| 模块 | 说明 |
| --- | --- |
| 账号 | 昵称 + 密码注册登录，JWT（30 天），bcrypt 存密码 |
| 身体档案 | 性别 / 年龄 / 身高 / 体重 / 目标（减脂·维持·增肌）/ 活动量；保存即用 Mifflin-St Jeor 算出 BMR、TDEE、每日热量与蛋白 / 碳水 / 脂肪目标 |
| 身体数据趋势 | 记录体重与腰 / 胸 / 臀围（同一天覆盖写），SVG 折线展示体重变化；记最新体重自动同步到档案，保证热量计算用最新体重 |
| 训练记录 | 预置 23 个动作（6 个肌群）；记录 重量 × 次数 × 组数 + RPE + 备注 + 日期，自动算容量；删除只能删自己的 |
| **AI 智能体（问教练页）** | 一句话可同时问「下次练多少 + 今天怎么吃」。模型自己决定调哪些工具：查训练历史、按渐进超负荷算下次重量、按档案算每日营养、检索健身知识库；**工具调用步骤实时展示**（调了什么、参数是什么、结果摘要、耗时），正文 SSE 流式吐字，回答带 `[1][2]` 引用 |
| 多轮会话记忆 | 对话落库为「会话 + 消息」，刷新页面 / 换设备后能从历史会话列表找回上下文继续追问；`/api/sessions` 增删查（只能操作自己的） |
| AI 教练建议 | 选一个动作 → 规则引擎给出下次重量 / 组数 / 次数（加重 / 保持 / 减载），大模型或模板结合档案与知识库写出两段建议 |
| 知识库问答 | 10 篇健身知识库文档（渐进超负荷、蛋白质、增肌/减脂热量、训练频率、平台期、热身、恢复、训练前后饮食…）切成 29 块向量化；混合检索 + 拒答门控；不相关的问题直接说不知道 |
| FitDay 导入 | `POST /api/import/fitday` JSON 适配层：按动作名映射后写入同一张训练记录表，逐条校验并报告跳过原因；等 FitDay 给正式导出/接口后只换数据来源 |
| 历史留存 | 每次教练建议落 `advice` 表，每次智能体对话（问题 / 工具步骤 / 引用 / 耗时）落 `agent_runs` 表 |

## 核心设计（面试主要讲这里）

**1）数字不由大模型算，规则引擎算完让模型解释**

- 下次重量（`internal/coach/progressive.go`，双渐进法）：
  - 最近一次做到 8 次且 RPE < 9.5（或没记录）→ **加重**：上肢 +2.5 kg、下肢 +5 kg，次数回落到 5 次；
  - 次数不到 8 → **保持**重量，下次争取多做 1 次；
  - 上次 RPE ≥ 9.5 → **保持**，不冒进；
  - 同一重量连续 2 次次数没有超过上次 → **减载** 10%（取整到 2.5 kg）。
- 每日热量（`nutrition.go`）：Mifflin-St Jeor → 乘活动系数（1.2 / 1.375 / 1.55 / 1.725）→ 减脂 −400、增肌 +300、维持不变；蛋白 2.0 / 1.8 / 1.6 g/kg，脂肪 0.8 / 1.0 / 0.9 g/kg，剩余给碳水（不低于 1 g/kg）。
- 大模型 prompt 里明确写死：**引用的数字必须与工具返回的一致，不许重算**。模型挂了或没配 key 就退回本地模板 / 本地编排（`local-fallback` / `local`），接口不报错。

**2）智能体：Function Calling 循环 + 4 个工具 + 事件流**

- 循环在 `internal/coach/agent.go`：`模型 → 要调工具 → 程序执行 → 结果以 tool 消息回填 → 再问模型`，最多 4 轮；同一轮可并行调多个工具（比如「下次练多少 + 今天怎么吃」第一轮同时调 `recommend_next_load` 和 `calc_nutrition`）。
- LLM 客户端 `internal/coach/llm.go` 走 OpenAI 兼容 `POST {base}/chat/completions`，`stream: true` + `tools`，自己解析 SSE：正文 `delta.content` 实时回调，`delta.tool_calls` 按 `index` 聚合（name 取首个非空分片、arguments 逐片拼接）。
- 四个工具（`internal/server/agent_tools.go`，按请求构造、绑定当前用户）：
  - `get_training_history {exercise?, limit?}`：某动作最近几次训练；`exercise` 支持全名 / 整句含全名 / 简称（「深蹲」→ 杠铃深蹲，`exerciseForms` 逐层去前缀）；
  - `recommend_next_load {exercise?}`：调 `NextWeight`，返回 `weight_kg / sets / reps / action / reason`；
  - `calc_nutrition {}`：读档案调 `CalcNutrition`，返回热量与三大营养素；没填档案返回带 `error` 的 tool 消息让模型自己解释；
  - `search_knowledge_base {query, top_k?}`：混合检索，返回 `[n] 《文档 · 小节》正文`，同一轮对话里引用编号全局递增、去重（`fitTools.refs`）。
- 容错：工具参数不是合法 JSON → 不执行，回 `{"error":"工具参数不是合法的 JSON 对象…"}` 让模型自我纠正；未知工具 → `unknown tool`；模型第一轮就失败 → 整体退化成本地编排；中途失败或轮数用完 → 用已成功的工具结果 + 引用拼本地兜底回答。
- 本地兜底（无 key）用关键词规则决定调哪些工具：训练意向 → `recommend_next_load`，个人营养意向（带「我 / 今天 / 帮我」等，通用知识问题不算）→ `calc_nutrition`，然后总是 `search_knowledge_base`（检索前用 `purifyQuery` 去掉数字、人称和疑问词，避免长句被稀释）。回答按 6 个字一片推 `delta`，前端行为和接模型时完全一致。
- 两种入口：`POST /api/ai/agent` 一次性返回；`POST /api/ai/agent/stream` 走 SSE：`step`（一次工具调用）→ `delta`（正文增量多次）→ `done`（完整结果）。
- SSE 经过 Nginx 必须关缓冲：服务端设 `X-Accel-Buffering: no`，`web/nginx.conf` 对 `/api/ai/agent/stream` 单独 `proxy_buffering off; proxy_cache off; proxy_read_timeout 300s;`，否则流式会变成一次性返回（本地直连看不出来，一上线就翻车）。

**3）RAG：混合检索 + 停用词过滤 + 可解释引用 + 可标定的拒答门控**

- 文档存在 `server/internal/coach/kb/*.md`，用 `go:embed` 打进二进制；启动时按 `## ` 小节切块（上限 320 字、60 字重叠），切块文本前拼上「文档名 · 小节名」；10 篇 → 29 块。
- 向量化双实现：默认**本地哈希向量**（中文二元组 + 英文词，FNV 哈希到 256 维并归一化），零成本、离线可跑；配了 `EMBED_API_KEY` 走 OpenAI 兼容 `/embeddings`（通义 `text-embedding-v3`，按 10 条一批）。切块向量存 `kb_chunks` 表（JSON 数组文本，MySQL / SQLite 通用）。
- 疑问词 / 停用词（怎么、多少、多久、如何、一次…）在 `tokens()` 里统一剔除，不作为特征——不剔除的话「红烧肉怎么做」能蹭到标题「怎么分配到每一餐」的分。
- 融合分 = 0.6 × 向量余弦 + 0.4 × 关键词覆盖率，只用于排序。
- **拒答门控**看分量而不是绝对分：关键词覆盖 ≥ 0.22 **或** 余弦 ≥ 0.35 才算命中，否则返回空、直接说「知识库里没有找到」。原因：本地哈希向量对域外问题也有 0.1–0.3 的余弦噪声底，融合分在误答与误拒之间没有干净分界；而口语化提问（「深蹲重量上不去怎么办」融合分只有 0.19）关键词覆盖 0.25 能正常命中。**早期拍的绝对阈值 0.08 会让 10 条负样本全部误答**，是评测集抓出来的（见下）。
- 有大模型时 system prompt 限定只能依据资料、句末标 `[1][2]`；资料不足直接说不知道。

**4）存储与连续性**

- `DB_DRIVER=mysql|sqlite` 一套 GORM 模型（本地零依赖用 SQLite，生产 MySQL 8）。
- 连续训练天数：Redis Set 存每人的训练日期（`SADD nest:checkin:{uid} date`），`SISMEMBER` 从今天往前数；没配 `REDIS_ADDR` 自动用内存实现，接口不变。今天没练则从昨天开始数（连续未断）。

## 评测（`go run ./cmd/eval`，不用 key）

40 条评测集（`internal/coach/evalset.json`）：30 条正样本（答案能在知识库某个小节定位到，`docs` 列出可接受的文档）+ 10 条负样本（知识库答不了，如「今天股市涨了吗」「红烧肉怎么做才好吃」，正确行为是拒答）。只评检索与拒答，不评生成；与线上同口径（走 `SearchRelevant` 门控）。

**知识库 29 块 · 向量 local-hash-256 · 默认 0.6 向量 + 0.4 关键词 · 门控 关键词 ≥ 0.22 或 余弦 ≥ 0.35：**

| 检索配置 | Recall@1 | Recall@3 | MRR@3 | 负样本拒答率 | 误答 |
| --- | --- | --- | --- | --- | --- |
| 纯向量 (1.0 / 0.0) | 96.7% | 100.0% | 0.983 | 100.0% | 0/10 |
| 纯关键词 (0.0 / 1.0) | 93.3% | 100.0% | 0.967 | 100.0% | 0/10 |
| 混合 (0.7 / 0.3) | 100.0% | 100.0% | 1.000 | 100.0% | 0/10 |
| **混合 (0.6 / 0.4) ← 默认** | **100.0%** | **100.0%** | **1.000** | **100.0%** | **0/10** |
| 混合 (0.5 / 0.5) | 100.0% | 100.0% | 1.000 | 100.0% | 0/10 |

**拒答门控扫描（默认权重，只换门控）：**

| 关键词门控 | 余弦门控 | Recall@1 | Recall@3 | 负样本拒答率 | 说明 |
| --- | --- | --- | --- | --- | --- |
| 关闭 | 关闭 | 100.0% | 100.0% | 0.0% | 只看融合分 > 0.04，等于最早的实现，10 条负样本全误答 |
| 0.15 | 0.35 | 100.0% | 100.0% | 80.0% | 2 条负样本关键词踩线 |
| **0.22** | **0.35** | **100.0%** | **100.0%** | **100.0%** | 默认 |
| 0.30 | 0.35 | 96.7% | 96.7% | 100.0% | 正样本开始被误拒 |
| 0.22 | 0.25 | 100.0% | 100.0% | 80.0% | 余弦门控太松，2 条负样本靠余弦混进来 |
| 0.22 | 0.45 | 100.0% | 100.0% | 100.0% | 可接受，但留给「换种说法」的余弦余量更小 |

**怎么读这组数（也是面试时的话术）**

- 混合比纯向量 Recall@1 高 3.3 个百分点、比纯关键词高 6.7 个百分点（本地哈希向量下差距不大，因为评测问题里带不少原文词；真正拉开差距要等接上语义 embedding 后重跑）。
- 拒答率从 0% 做到 100%，靠的不是把阈值调高（调高会开始误拒正样本），而是加了「疑问词不进特征」和「关键词覆盖 / 余弦双门控」两条。这是跑评测才发现的，不是拍脑袋写的规则。
- **局限要说清**：评测集 40 条、一个人标注、规模小；只评检索不评答案；换 embedding 模型或扩知识库后门控阈值必须重标（`go run ./cmd/eval -v` 一条命令出全部表格和未命中明细）。
- 复现：`cd server && go run ./cmd/eval -v`（`-json out.json` 可导出）。

## 生成质量评测（`go run ./cmd/llmeval`，需要 key）

检索评测只覆盖「找得到、拒得对」，没覆盖「说得对不对」。`cmd/llmeval` 补上生成这一环：给每个用例造好确定的训练记录 / 档案，让智能体**真实跑一遍 Function Calling**，再断言两件事——

1. **数字一致性**：回答里的关键数字必须与规则引擎的确定性输出一致（如「深蹲 60kg×8 下次」必须出现 65 kg；「25 岁男 178/75 增肌」必须出现 3001 kcal、135 g 蛋白）。数字由规则引擎算、模型只许原样引用，这里直接验证这条「不许重算」的约束有没有守住。
2. **拒答行为**：域外问题（「今天股市涨了吗」「红烧肉怎么做」）必须拒答，不能硬编。

实测（`deepseek-flash`）5 个用例 100% 通过。这套评测的价值在于：它把「模型会不会编数字」这种平时只能靠感觉的问题，变成了可以持续回归的断言；模型换了、prompt 改了、规则引擎动了，跑一遍就知道有没有破坏这条红线。

> 说明：`llmeval` 用独立 SQLite（`SQLITE_PATH` 指到临时文件）跑，不碰线上数据。用例目前 5 条、覆盖「下次重量（加重/保持）」「营养计算」「两类拒答」，扩充方向是加「减载、未填档案提示、引用编号真实性」。

## 目录

```
fit-coach/
├── server/
│   ├── main.go                 启动：DB → 动作库种子 → KB 索引 → 链路装配
│   ├── .env.example            DeepSeek 配置模板（复制成 .env，启动时自动读取）
│   ├── cmd/eval/               评测命令：权重对比 + 门控扫描 + 未命中明细
│   ├── cmd/llmcheck/           真实模型自检：连通性 / 首字延迟 / token / 工具循环
│   ├── cmd/llmeval/            生成质量评测：数字一致性 + 拒答行为（真实跑智能体）
│   └── internal/
│       ├── config/             环境变量
│       ├── model/              User / Profile / Exercise / TrainingLog / KBChunk / Advice / AgentRun
│       ├── store/              打开 DB + AutoMigrate + 动作库种子
│       ├── cache/              连续训练天数：Redis 实现 + 内存实现
│       ├── coach/              规则与 AI：progressive / nutrition / rag / embed / llm / agent
│       │                       + kb/*.md（10 篇）+ evalset.json（40 条）+ 单测
│       └── server/             Gin 路由、JWT 中间件、各接口 handler
│                               （agent_tools.go = 4 个工具；handlers_agent.go = 智能体接口 + SSE）
├── web/                        Vue 3 + Vite 移动端（登录 / 首页 / 训练 / 问教练 / 我的）
├── scripts/smoke.mjs           接口冒烟：104 项断言（无需大模型 key）
├── scripts/shot.mjs            演示数据 + 无头 Chrome 逐页截图（shots/）
└── docker-compose.yml          mysql + redis + server + web(nginx)
```

## 本地启动

**零依赖模式（不装 MySQL / Redis / 不配 key 也能跑）**

```bash
cd server && go run .            # :8080，数据落 server/data/fitcoach.db
```

**前端**

```bash
cd web && npm install
npm run dev                      # http://localhost:5173，/api 代理到 :8080
```

**单端口模式**（前端打包后由 Go 托管）

```bash
cd web && npm run build && cd ..
cd server && WEB_DIR=../web/dist go run .
# 打开 http://localhost:8080
```

**接 DeepSeek（默认通道，只差一个 key）**

```bash
cd server
cp .env.example .env        # 只填 LLM_API_KEY=sk-xxx，其余默认已指向 DeepSeek
go run ./cmd/llmcheck       # 先自检：连通性 / 首字延迟 / token / 工具循环
go run .                    # 或 WEB_DIR=../web/dist go run . 单端口托管前端
```

`.env` 在启动时自动读取（`config.Load` 里的 `loadDotEnv`），优先级是「命令行/容器环境变量 > `.env` > 代码默认值」，所以本地只改文件、线上照旧用环境变量注入。默认 `LLM_BASE_URL=https://api.deepseek.com/v1`、`LLM_MODEL=deepseek-flash`，不用改（DeepSeek 官方当前模型名为 `deepseek-flash` 和 `deepseek-v4-pro`，早期的 `deepseek-chat` 已从价格表下线；若接口报模型不存在，就改 `LLM_MODEL`）。

`llmcheck` 做两件事，不连数据库：① 一次普通问答验证 key / 网络 / 模型名，打印首字延迟与 token；② 用固定样例工具问「我深蹲 60kg 做了 8 次，下次该练多少？今天怎么吃？」，看模型是否真的触发 `recommend_next_load` / `calc_nutrition` / `search_knowledge_base`，回答里的数字是否与工具结果一致（应出现 65 kg、3001 kcal）。401 / 402 / 429 会直接给出排查提示。

> **DeepSeek 没有 embedding 接口**：配好 `LLM_API_KEY` 后对话切到 DeepSeek，检索向量仍走本地哈希；只有再配 `EMBED_API_KEY` 才会换成通义 `text-embedding-v3`。换通义对话则改 `LLM_BASE_URL=https://dashscope.aliyuncs.com/compatible-mode/v1`、`LLM_MODEL=qwen-plus`。

> 两个开关相互独立：只配 `LLM_API_KEY` → 智能体用真模型做 Function Calling，检索仍走本地哈希向量；再配 `EMBED_API_KEY` → 向量也换成远程。换 embedding 或改了切块/停用词逻辑后，**必须清掉 `kb_chunks` 表**（本地删 `server/data/`）让启动时重新索引，并用 `go run ./cmd/eval` 重新标定门控阈值。

**Docker Compose（MySQL + Redis + 前后端）**

```bash
docker compose up -d --build     # 打开 http://localhost:8088
```

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `APP_ADDR` | `:8080` | 监听地址 |
| `JWT_SECRET` | `dev-secret-change-me` | 生产必须改 |
| `DB_DRIVER` | `sqlite` | `mysql` 或 `sqlite` |
| `DB_DSN` | `root:root@tcp(127.0.0.1:3306)/fitcoach?...` | `DB_DRIVER=mysql` 时使用 |
| `SQLITE_PATH` | `data/fitcoach.db` | `DB_DRIVER=sqlite` 时使用 |
| `REDIS_ADDR` / `REDIS_PASSWORD` / `REDIS_DB` | 空 / 空 / `0` | 为空时连续天数用内存实现 |
| `WEB_DIR` | 空 | 设置后由 Go 托管该目录的前端构建产物 |
| `LLM_BASE_URL` / `LLM_API_KEY` / `LLM_MODEL` | DeepSeek / 空 / `deepseek-flash` | OpenAI 兼容对话模型；key 为空走本地编排/模板 |
| `EMBED_BASE_URL` / `EMBED_API_KEY` / `EMBED_MODEL` | 通义 / 空 / `text-embedding-v3` | key 为空走本地哈希向量 |

本地开发可以把变量写进 `server/.env`（模板见 `server/.env.example`，已被 `.gitignore` 忽略）；部署时仍建议用环境变量或 compose 注入。

## 接口

除 `/api/auth/*` 外都需要 `Authorization: Bearer <token>`，错误统一 `{"error": "中文提示"}`。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/api/auth/register` / `login` | `{nickname, password}` → `{token, user}` |
| GET / PUT | `/api/profile` | 读取 / 保存身体档案，返回 `{profile, nutrition}` |
| GET | `/api/exercises?muscle=` | 动作库（23 个，按肌群可过滤） |
| GET | `/api/logs?exercise_id=&limit=` | 训练记录（日期倒序，含 `volume_kg`、动作名） |
| POST | `/api/logs` | `{exercise_id, date?, weight_kg, reps, sets, rpe?, note?}`，日期默认今天；返回记录 + 连续天数 |
| DELETE | `/api/logs/:id` | 只能删自己的 |
| POST | `/api/import/fitday` | `{records:[{date, exercise, weight_kg, reps, sets, rpe?, note?}]}` |
| GET | `/api/body` | 身体数据时间序列（日期升序），画趋势曲线用 |
| POST | `/api/body` | `{date?, weight_kg, waist_cm?, chest_cm?, hip_cm?}`，同一天覆盖写；记最新体重会同步到档案 |
| DELETE | `/api/body/:id` | 只能删自己的 |
| GET | `/api/dashboard` | 首页聚合：本周统计、连续天数、营养目标、最近 5 条、按动作汇总的历史、最近一次建议 |
| POST | `/api/ai/coach` | `{exercise_id?}`（不传取最近练的动作）→ 下次安排 + 营养 + 建议文本 + 知识库引用 |
| POST | `/api/ai/ask` | `{question}` → `{answer, citations, source}`（单轮 RAG，不调工具） |
| POST | `/api/ai/agent` | `{message, history?, session_id?}` → `{answer, steps[], citations[], source, rounds, usage, latency_ms, session_id?}`，一次性返回，调试/测试用 |
| POST | `/api/ai/agent/stream` | `{message, history?, session_id?}` → SSE：`event: step` / `delta` / `done`（格式见下）；带 session_id 会把本轮问答落进会话 |
| GET | `/api/sessions` | 会话列表（最近更新倒序，只带标题） |
| GET | `/api/sessions/:id` | 单个会话 + 全部消息（含工具步骤、引用） |
| DELETE | `/api/sessions/:id` | 删除会话（只能删自己的） |
| GET | `/healthz` | 状态 + 当前 llm / embedder / kb 切片数 |

> `history` 是多轮会话的历史对话：`[{role:"user"|"assistant", content}]`，旧在前，最多 8 轮、每轮 300 字（后端会再做裁剪）。不传就是单轮。前端「问教练」页自动把本轮之前的对话带上，让「那再给我加点碳水」能接住上一轮的答案。

**SSE 事件格式**（`POST /api/ai/agent/stream`，响应头 `Content-Type: text/event-stream`、`X-Accel-Buffering: no`）：

```
event: step
data: {"index":0,"tool":"recommend_next_load","args":{"exercise":"我深蹲 60kg..."},"summary":"杠铃深蹲 下次建议 65 kg，5 组 × 5 次（加重）。…","ms":0}

event: delta
data: {"text":"下次怎么练："}

event: done
data: {"answer":"…","steps":[…],"citations":[…],"source":"local","rounds":1,"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0},"latency_ms":2}
```

`usage` 是这次问答的真实 token 成本：有 key 时按轮（工具往返 + 最终回答）累加，流式模式下通过 `stream_options.include_usage` 拿到的最后一帧 usage 汇总；本地模式为 0。前端会在回答头部显示 `模型 · 耗时 · 轮数 · tokens`，`agent_runs.tokens` 也会落库。

## 测试

```bash
# 1) 规则、RAG、智能体单元测试（无需启动服务）
cd server && go test ./internal/coach/ -v

# 2) 接口冒烟（先启动后端；不配 key 走本地编排即可）
node scripts/smoke.mjs http://127.0.0.1:8080

# 3) 检索评测（权重对比 + 门控扫描 + 未命中明细）
cd server && go run ./cmd/eval -v

# 4) 截图（需要本机 Chrome；造演示数据 + 四页截图到 shots/）
node scripts/shot.mjs shots

# 5) 真实模型自检（需要 LLM_API_KEY，写在 server/.env 或临时注入）
cd server && go run ./cmd/llmcheck
```

- 单测覆盖：本地向量相似度、知识库检索命中、渐进超负荷 7 种分支、营养公式男女两例、LLM 普通对话 mock、远程 embedding 分批 10 条；**ChatStream**（并行 tool_calls 增量聚合、正文增量、tools 放弃后的请求不再带 tools、非 2xx / 空流报错）；**Agent 循环**（工具结果以 `tool` 消息回填且 `tool_call_id` 对齐、同轮并行两工具、二次请求 messages 结构、非法参数不执行并回填错误、未知工具、首轮失败整体退化本地、中途失败用成功工具 + 引用兜底、无 key 本地编排按需调工具 / 拒答 / 未填档案提示）；**多轮会话**（history 拼入 messages 且角色合法、system 角色被剔除、超长裁剪、超 6 轮取最近）；**评测基线回归**（Recall@3 ≥ 0.90、负样本拒答 ≥ 0.90、混合 R@1 ≥ 纯向量）。
- 冒烟覆盖：鉴权、档案校验与营养数字、动作库、记录校验、越权删除、dashboard 聚合、教练建议（深蹲 60 kg×8 → 65 kg×5×5）、RAG 拒答（含「红烧肉怎么做才好吃」边界样本）、FitDay 导入跳过规则；**身体数据**（体重校验、同日覆盖、越权删除、记最新体重同步档案）；**智能体/SSE**（整句解析出「杠铃深蹲」→ 65 kg、三个工具都被调用、3001 kcal、纯知识问题只调检索、无关问题拒答、没档案的用户拿不到别人数字、工具失败带 `error`、多轮 history 追问与超 8 轮拒绝、SSE 事件顺序 step→delta→done、delta 拼接 === done.answer、`X-Accel-Buffering: no`、401/400 校验），共 104 项断言。

## 还没做 / 可以继续加

- **远程 embedding 未接**：检索向量目前走本地哈希（256 维，零依赖）。代码已预留 `EMBED_API_KEY` 开关和 OpenAI 兼容 `/embeddings` 客户端（通义 `text-embedding-v3`），填 key + 清 `kb_chunks` 表重建索引 + 重跑 `cmd/eval` 标定门控即可升级；README 里「真正拉开差距要等语义 embedding」的对比就是留给这一步。
- **MySQL / Redis 的 Docker Compose 链路未验证**：本机 Docker 守护进程没起，冒烟与截图走 SQLite + 内存分支。
- **FitDay 真实接口**：目前是 JSON 适配层，需要 FitDay 的导出格式或接口后再替换解析来源。
- 评测集 40 条（检索）、生成质量用例 5 条，单人标注；建议扩到 100+，并把「引用编号真实性」纳入 `llmeval` 断言。
- 知识库管理后台（新增/编辑 md 后重建索引的接口）；组间休息计时器、训练计划模板；体重/围度曲线目前只有体重画了折线，围度曲线可再加。

## 简历可以这样写（数字均为本地实测，换 embedding / 扩充评测集后请重测再改）

- 独立设计实现 fit-coach（Vue3 + Go/Gin + MySQL + Redis），基于 Function Calling 实现 4 工具智能体（训练历史 / 下次重量 / 每日营养 / 知识库检索），SSE 流式输出工具调用步骤与回答；规则引擎负责全部数值，模型只做解释与工具编排，无 key 时自动降级为本地编排；多轮会话落库持久化，刷新/换设备可续。
- 构建 40 条检索评测集（30 正 + 10 负），混合检索（0.6 向量 + 0.4 关键词）Recall@1 100%、MRR 1.000，负样本拒答率 100%（纯向量 96.7% / 0.983）；通过评测发现并修正早期阈值导致负样本 100% 误答的问题，改为关键词覆盖 + 余弦双门控。
- 补生成质量评测：真实跑智能体断言「关键数字与规则引擎一致」「域外问题拒答」，DeepSeek 实测 100% 通过，把「模型不编数字」从口头约束变成可回归的自动化断言。
