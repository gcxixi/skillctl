# skillctl

**`skillctl`** 是一个使用 Go 编写的个人 AI Coding Agent Skills 云端同步与包管理器。  
它支持将个人维护的 `SKILL.md` 技能目录确定性打包并同步至 **Cloudflare R2** 或 **阿里云 OSS**，同时采用参考 Vercel `npx skills` 的命令行交互体验（`upload` / `install` / `update`），一键挂载至 **Claude Code、Codex、Antigravity、Pi、DSH、Cursor、Gemini CLI、OpenCode** 等主流 AI 编程助手。

---

## 核心特性

- **统一存储抽象层 (`storage.Provider`)**：
  - **`r2` Provider**：基于 `aws-sdk-go-v2/service/s3` 对接 Cloudflare R2（自动处理 `auto` Region 与 `<account_id>.r2.cloudflarestorage.com` 端点）。
  - **`oss` Provider**：基于阿里云官方原生 `alibabacloud-oss-go-sdk-v2/oss` 对接阿里云 OSS（支持标准 Region、自定义域名 CNAME 与 `-internal` 内网端点）。
  - **`localfs` Provider**：本地文件系统存储后端，支持离线同步与零依赖端到端测试。
- **macOS `security` 钥匙串零明文托管**：
  - 原生调用 `/usr/bin/security`（macOS Keychain Generic Password）安全存取 R2 / OSS 的 `AccessKeyID` 与 `SecretAccessKey`，配置文件 `config.toml` **零明文密钥落盘**。
  - 同时支持 `skillctl auth set` 交互式隐藏输入，以及 `security://<service>/<account>` 自定义钥匙串条目引用。
- **确定性内容寻址与原子同步**：
  - 自动过滤 `.git`、`node_modules`、`.DS_Store`、`__pycache__` 等无关目录，按路径与可执行位（`0755`/`0644`）生成可复现 `.tar.gz` 归档与 SHA-256 `TreeHash`。
  - `upload` 自动比对远端哈希实现幂等秒传；`update` 单次读取 `index.json` 增量拉取变更包，解压校验通过后原子替换目录，确保脚本可执行权限不丢失。
- **多 Agent 软链挂载与独立锁文件**：
  - 单一事实源落盘于 `.agents/skills/<name>`（全局为 `~/.agents/skills/<name>`），按需通过符号链接（`symlink`）或独立副本（`--copy`）挂载到各 Agent 专属目录。
  - 使用独立锁文件 `~/.agents/.skillctl-lock.json`（全局）与 `skillctl-lock.json`（项目），与社区 `npx skills` 的 `.skill-lock.json` 互不干扰。

---

## 系统架构

```mermaid
flowchart LR
    subgraph CLI["CLI 命令层"]
        UP["upload / push"]
        IN["install / add"]
        UD["update / check"]
        AU["auth (macOS security)"]
    end

    subgraph CORE["同步与安装引擎"]
        PKG["Deterministic tar.gz + TreeHash"]
        SYNC["Registry Indexer (index.json & manifest.json)"]
        MNT["Multi-Agent Mounter (Symlink / Copy)"]
    end

    subgraph STORE["storage.Provider 接口"]
        R2["Cloudflare R2 (aws-sdk-go-v2)"]
        OSS["Alibaba Cloud OSS (oss-go-sdk-v2)"]
        FS["LocalFS (Offline / Test)"]
    end

    CLI --> CORE
    CORE --> STORE
    STORE --> R2
    STORE --> OSS
    STORE --> FS
```

---

## 安装

### 方式 1：从 GitHub Releases 下载预编译二进制（推荐）

前往 [Releases](https://github.com/gcxixi/skillctl/releases) 下载对应系统架构的二进制文件，或通过命令行一键安装（以 macOS Apple Silicon 为例）：

```bash
# macOS Apple Silicon (darwin/arm64)
curl -fSL https://github.com/gcxixi/skillctl/releases/latest/download/skillctl_$(curl -fsSL https://api.github.com/repos/gcxixi/skillctl/releases/latest | grep '"tag_name"' | cut -d'"' -f4)_darwin_arm64.tar.gz \
  | tar -xz -C /usr/local/bin skillctl
chmod +x /usr/local/bin/skillctl
```

### 方式 2：使用 Go 工具链编译安装

```bash
go install github.com/gcxixi/skillctl/cmd/skillctl@latest
```

### 方式 3：克隆源码编译

```bash
git clone https://github.com/gcxixi/skillctl.git
cd skillctl
make build
# 产物位于 ./bin/skillctl
```

---

## 快速上手：将 R2 / OSS Token 存入 macOS `security`

### 第 1 步：生成配置文件（不含任何密钥）

```bash
skillctl config init
```

编辑生成的 `~/.config/skillctl/config.toml`，填入你的 Bucket 与账号/地域信息（**无需填写 AK/SK**）：

```toml
default_profile = "r2"
default_agents = ["claude-code", "codex", "antigravity", "pi", "dsh"]
install_mode = "symlink" # "symlink" 或 "copy"

[profiles.r2]
provider = "r2"
account_id = "your_cloudflare_account_id"
bucket = "my-skills"
prefix = "skills"

[profiles.oss]
provider = "oss"
region = "cn-hangzhou"
bucket = "my-skills"
prefix = "skills"
# 可选自定义端点或内网端点：
# endpoint = "oss-cn-hangzhou-internal.aliyuncs.com"
```

### 第 2 步：将 Token 安全存入 macOS `security` (Keychain)

#### 方法 A：使用 `skillctl auth set` 交互式录入（推荐，终端不回显、不留历史记录）

```bash
# 录入 R2 凭证（底层调用 /usr/bin/security add-generic-password -U -s skillctl ...）
skillctl auth set r2

# 录入阿里云 OSS 凭证
skillctl auth set oss

# 检查凭证读取状态（自动脱敏展示，绝不输出明文）
skillctl auth status
```

#### 方法 B：直接使用系统原生 `security` 命令录入或引用已有条目

你也可以直接在终端通过 macOS `security` 命令手动写入：

```bash
# 按默认约定写入 service="skillctl"
security add-generic-password -U -s "skillctl" -a "r2/access_key_id" -w "YOUR_R2_ACCESS_KEY_ID"
security add-generic-password -U -s "skillctl" -a "r2/secret_access_key" -w "YOUR_R2_SECRET_ACCESS_KEY"

security add-generic-password -U -s "skillctl" -a "oss/access_key_id" -w "YOUR_OSS_ACCESS_KEY_ID"
security add-generic-password -U -s "skillctl" -a "oss/secret_access_key" -w "YOUR_OSS_ACCESS_KEY_SECRET"
```

如果你在钥匙串中已有其他命名的条目（例如 `-s my-cloud -a r2-ak`），可在 `config.toml` 中通过 `security://` URI 直接引用：

```toml
[profiles.r2]
provider = "r2"
account_id = "your_cloudflare_account_id"
bucket = "my-skills"
access_key_id = "security://my-cloud/r2-ak"
secret_access_key = "security://my-cloud/r2-sk"
```

---

## 命令使用指南

### 1. 上传本地技能 (`upload` / `push`)

支持上传单个包含 `SKILL.md` 的技能目录，或自动扫描仓库根目录（`./skills/*/SKILL.md` 或 `./*/SKILL.md`）批量上传：

```bash
# 上传单个 skill 目录（使用默认 profile）
skillctl upload ./skills/bark-notify

# 扫描并上传当前仓库下的全部 skills
skillctl upload . --all

# 仅上传指定 skill，打上版本标签，并指定使用阿里云 OSS profile
skillctl upload . --skill x-to-md --tag v1.2.0 -p oss

# 预演打包与哈希计算（不执行网络上传）
skillctl upload . --all --dry-run
```

### 2. 安装技能 (`install` / `add` / `i`)

语法对齐 Vercel `npx skills add`：

```bash
# 查看远端存储桶中所有可安装的技能列表
skillctl install --list

# 全局安装指定技能到 Claude、Codex、Antigravity、Pi、DSH
skillctl install bark-notify x-to-md -g -a claude,codex,antigravity,pi,dsh

# 全局一键安装远端全部技能（使用 config.toml 中的 default_agents 或自动探测本机已装 Agent）
skillctl add --all -g -y

# 安装固定历史版本到当前项目目录
skillctl install bark-notify@v1.0.0 -a claude,pi

# 使用物理复制代替符号链接
skillctl install x-to-md -g -a antigravity --copy
```

### 3. 检查与更新技能 (`update` / `check`)

```bash
# 仅检查全局已安装技能是否有远端更新（不改动本地文件）
skillctl check -g
# 等价于：skillctl update -g --check

# 更新全局所有已安装技能至远端最新版本
skillctl update -g

# 仅更新当前项目下的指定技能
skillctl update bark-notify
```

### 4. 列表、卸载与 Agent 检测 (`list` / `remove` / `agents`)

```bash
# 查看本地已安装技能（加 -g 查看全局）
skillctl list -g

# 查看远端 R2 / OSS 中的全部技能索引
skillctl list --remote

# 卸载本地技能并自动清理所有关联 Agent 目录的软链
skillctl remove bark-notify -g

# 查看所有内置支持的 AI Agent、别名、路径与本机探测状态
skillctl agents
```

---

## 支持的 AI Coding Agents 矩阵

`skillctl` 将技能主文件统一落盘至 `.agents/skills/<name>`（全局为 `~/.agents/skills/<name>`），并挂载至各 Agent 的标准发现目录：

| Agent 标识 (`-a`) | 可用简写别名 | 全局技能目录 (`-g`) | 项目级技能目录 |
| :--- | :--- | :--- | :--- |
| **`claude-code`** | `claude`, `claude-code` | `~/.claude/skills` | `.claude/skills` |
| **`codex`** | `codex`, `openai-codex` | `~/.codex/skills` | `.codex/skills` |
| **`antigravity`** | `antigravity`, `agy`, `antigravity-cli` | `~/.gemini/config/skills` | `.agent/skills` |
| **`pi`** | `pi`, `pi-coding-agent` | `~/.pi/agent/skills` | `.pi/skills` |
| **`dsh`** | `dsh`, `deepseek-harness` | `~/.dsh/skills` | `.dsh/skills` |
| **`cursor`** | `cursor` | `~/.cursor/skills` | `.cursor/skills` |
| **`gemini-cli`** | `gemini`, `gemini-cli` | `~/.gemini/skills` | `.gemini/skills` |
| **`opencode`** | `opencode` | `~/.config/opencode/skills` | `.opencode/skills` |
| **`windsurf`** | `windsurf`, `codeium` | `~/.codeium/windsurf/skills` | `.windsurf/skills` |
| **`cline`** | `cline` | `~/.cline/skills` | `.cline/skills` |
| **`roo`** | `roo`, `roo-code` | `~/.roo/skills` | `.roo/skills` |
| **`github-copilot`** | `copilot`, `github-copilot` | `~/.copilot/skills` | `.github/skills` |
| **`amp`** | `amp` | `~/.config/agents/skills` | `.agents/skills` |
| **`kimi`** | `kimi`, `kimi-code-cli` | `~/.kimi/skills` | `.kimi/skills` |
| **`universal`** | `universal`, `agents` | `~/.agents/skills` | `.agents/skills` |

> 传入 `-a all` 可一次性挂载到上述全部 Agent 目录。

---

## 环境变量参考（CI / 无头 Linux 服务器）

在无图形钥匙串的 Linux 服务器或 CI 环境中，可直接通过环境变量驱动（优先级高于配置文件）：

| 环境变量 | 说明 |
| :--- | :--- |
| `SKILLCTL_PROFILE` | 指定生效的 Profile 名称 |
| `SKILLCTL_PROVIDER` | 存储后端：`r2`、`oss` 或 `localfs` |
| `SKILLCTL_BUCKET` | 对象存储 Bucket 名称 |
| `SKILLCTL_PREFIX` | 对象路径前缀（默认 `skills`） |
| `SKILLCTL_ACCOUNT_ID` | Cloudflare Account ID（兼容 `R2_ACCOUNT_ID`） |
| `SKILLCTL_REGION` | 阿里云 OSS Region，如 `cn-hangzhou`（兼容 `OSS_REGION`） |
| `SKILLCTL_ENDPOINT` | 自定义存储 Endpoint |
| `SKILLCTL_ACCESS_KEY_ID` | Access Key ID（兼容 `R2_ACCESS_KEY_ID` / `OSS_ACCESS_KEY_ID`） |
| `SKILLCTL_SECRET_ACCESS_KEY` | Secret Access Key（兼容 `R2_SECRET_ACCESS_KEY` / `OSS_ACCESS_KEY_SECRET`） |
| `SKILLCTL_SESSION_TOKEN` | 可选 STS 临时令牌 |

---

## 远端存储对象布局

```text
<prefix>/                                         # 默认 "skills"
├── index.json                                    # 全局技能版本与哈希汇总索引
└── packages/
    └── <skill-name>/
        ├── manifest.json                         # 单技能元数据及历史版本字典
        └── blobs/
            └── sha256-<64hex>.tar.gz             # 确定性内容寻址压缩包
```

---

## License

[MIT](./LICENSE)
