# skillctl

**`skillctl`** 是一个使用 Go 编写的个人 AI Coding Agent Skills 云端同步与包管理器。  
它采用类似 ChartMuseum 的 **全局可读 `index.yaml` 索引 + 固定 `<name>.tgz` 归档包** 模型，将个人维护的 `SKILL.md` 技能目录同步至 **Cloudflare R2** 或 **阿里云 OSS**，支持搜索审计本机各 Agent 已安装的技能，并参考 Vercel `npx skills` 的交互习惯（`search` / `upload` / `install` / `update`），一键挂载至 **Claude Code、Codex、Antigravity、Pi、DSH、Cursor、Gemini CLI、OpenCode** 等主流 AI 编程助手。

---

## 核心特性

- **统一存储抽象层 (`storage.Provider`)**：
  - **`r2` Provider**：基于 `aws-sdk-go-v2/service/s3` 对接 Cloudflare R2（自动处理 `auto` Region 与 `<account_id>.r2.cloudflarestorage.com` 端点）。
  - **`oss` Provider**：基于阿里云官方原生 `alibabacloud-oss-go-sdk-v2/oss` 对接阿里云 OSS（支持标准 Region、自定义域名 CNAME 与 `-internal` 内网端点）。
  - **`localfs` Provider**：本地文件系统存储后端，支持离线同步与零依赖端到端测试。
- **本机全 Agent 技能搜索与严格上传完整性校验**：
  - **`skillctl search`（别名 `scan` / `find`）**：一键扫描当前机器上 Claude、Codex、Antigravity、Pi、DSH 等所有 Agent 目录下的技能，识别符号链接真实路径，并醒目标记不符合规范的异常目录。
  - **多源灵活上传**：支持直接上传**当前目录**、**任意绝对/相对路径**、**指定本地 Agent 下的指定 Skill**（如 `skillctl upload -a antigravity -s bark-notify`），以及多技能仓库批量上传。
  - **强制完整性门禁**：上传前严格校验根目录精确大小写的 `SKILL.md`、合法的 YAML Frontmatter（必填 `name` 与 `description`）以及内部无损坏死软链，确保上传到远端的 `.tgz` 下载到任何平台均可直接使用。
- **ChartMuseum 风格全局 `index.yaml` + 零膨胀 `.tgz` 分发**：
  - 远端仅维护单一可读的 `index.yaml` 与每个技能最新的一份 `packages/<name>.tgz`，Bucket 零历史垃圾包堆积。
  - 通过确定性目录哈希（`treeHash`）+ 压缩包摘要（`digest: sha256:...`）驱动同步：内容未变自动跳过上传，下载解压双重完整性校验，完整保留 `scripts/` 下的 `0755` 可执行权限。
  - 内置 `skillctl reindex`（对标 `helm repo index`）：可随时扫描远端 `packages/*.tgz` 自动重建修复 `index.yaml`。
- **macOS `security` 钥匙串零明文托管**：
  - 原生调用 `/usr/bin/security`（macOS Keychain Generic Password）安全存取 R2 / OSS 的 `AccessKeyID` 与 `SecretAccessKey`，配置文件 `config.toml` **零明文密钥落盘**。

---

## 系统架构与远端对象布局

```mermaid
flowchart LR
    subgraph CLI["CLI 命令层"]
        SC["search / scan"]
        UP["upload / push"]
        IN["install / add"]
        UD["update / check"]
        RI["reindex"]
        AU["auth (macOS security)"]
    end

    subgraph CORE["校验、同步与安装引擎"]
        VAL["Strict Skill Validator (SKILL.md & Tree)"]
        PKG["Deterministic .tgz + TreeHash"]
        IDX["Global Catalog (index.yaml)"]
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

### 远端 Bucket 目录结构与 `index.yaml` 示例

```text
skills/                                   # prefix (默认 "skills")
├── index.yaml                            # 全局唯一可读 YAML 索引
└── packages/
    ├── bark-notify.tgz                   # 固定包名，更新时原地覆盖，零冗余膨胀
    ├── gitea.tgz
    └── x-to-md.tgz
```

```yaml
apiVersion: v1
generated: 2026-12-01T10:30:00Z
skills:
  bark-notify:
    name: bark-notify
    description: Send and troubleshoot notifications through a self-hosted Bark server...
    treeHash: 75f23d67692a68430c5716f73d6c883d60161869ab53631edd87abc538b7b929
    digest: sha256:f70f2eeca458d088e2515bb1e57bf38acb480bad364c78ee80869599e87b65b9
    size: 2103
    fileCount: 2
    updated: 2026-12-01T10:30:00Z
    url: packages/bark-notify.tgz
```

---

## 安装

### 方式 1：从 GitHub Releases 下载预编译二进制（推荐）

前往 [Releases](https://github.com/gcxixi/skillctl/releases) 下载对应系统架构的压缩包，或通过命令行一键安装（以 macOS Apple Silicon 为例）：

```bash
TAG=$(curl -fsSL https://api.github.com/repos/gcxixi/skillctl/releases/latest | grep '"tag_name"' | cut -d'"' -f4)
curl -fSL "https://github.com/gcxixi/skillctl/releases/download/${TAG}/skillctl_${TAG}_darwin_arm64.tar.gz" \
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
```

### 第 2 步：将 Token 安全存入 macOS `security` (Keychain)

```bash
# 交互式录入（终端不回显、不留 shell 历史）
skillctl auth set r2
skillctl auth set oss
skillctl auth status

# 或使用系统原生 security 命令手动写入：
security add-generic-password -U -s "skillctl" -a "r2/access_key_id" -w "YOUR_R2_ACCESS_KEY_ID"
security add-generic-password -U -s "skillctl" -a "r2/secret_access_key" -w "YOUR_R2_SECRET_ACCESS_KEY"
```

> 若钥匙串中已有自定义命名的条目，可在 `config.toml` 中使用 `access_key_id = "security://<service>/<account>"` 直接引用。

---

## 命令使用指南

### 1. 搜索本机各 Agent 下的技能 (`search` / `scan` / `find`)

扫描本机全局（`$HOME`）与当前项目下各个 AI Agent 目录已安装的技能，并自动审计目录结构合法性：

```bash
# 扫描当前机器上所有 Agent 下的全部技能（自动标注软链指向与异常无效目录）
skillctl search

# 按关键字搜索技能名称或描述
skillctl search android

# 仅查看指定 Agent 下的技能（加 --valid-only 隐藏非标准目录）
skillctl search -a antigravity,claude,pi,codex,dsh --valid-only
```

### 2. 上传技能 (`upload` / `push`) 与完整性校验

所有上传操作均强制执行**完整性门禁**：目标目录根下必须存在精确大写的 `SKILL.md`、包含非空 `name` 与 `description` 的合法 YAML Frontmatter，且内部无损坏符号链接。

```bash
# 场景 A：直接上传当前目录（严格校验 ./SKILL.md 完整性）
cd /path/to/my-skill
skillctl upload

# 场景 B：指定任意绝对路径（或相对/~路径）上传单个技能
skillctl upload /Users/sundust/.gemini/config/skills/android-compose-dev

# 场景 C：直接上传本机指定 Agent 下的指定技能（支持软链自动解引用打包）
skillctl upload -a antigravity -s android-compose-dev,macos-swiftui-dev
skillctl upload -a claude rex

# 场景 D：上传指定 Agent 下或技能集合仓库下的全部合规技能
skillctl upload -a antigravity --all
skillctl upload /Users/sundust/workspace/skills --all

# 预演完整性校验与哈希计算（不执行网络上传）
skillctl upload -a antigravity --all --dry-run
```

### 3. 安装技能 (`install` / `add` / `i`)

语法对齐 Vercel `npx skills add`：

```bash
# 查看远端 index.yaml 中所有可安装的技能列表
skillctl install --list

# 全局安装指定技能到 Claude、Codex、Antigravity、Pi、DSH
skillctl install bark-notify x-to-md -g -a claude,codex,antigravity,pi,dsh

# 全局一键安装远端全部技能
skillctl add --all -g -y

# 使用物理复制代替符号链接
skillctl install x-to-md -g -a antigravity --copy
```

### 4. 检查与更新技能 (`update` / `check`)

```bash
# 单次读取远端 index.yaml，检查全局已安装技能是否有哈希变更
skillctl check -g

# 更新全局所有有变更的技能
skillctl update -g
```

### 5. 自升级、列表、索引重建与卸载 (`upgrade` / `list` / `reindex` / `remove`)

```bash
# 拉取 GitHub 最新 Release 并原地升级当前 skillctl 可执行文件（自动校验 checksums.txt）
skillctl upgrade
skillctl upgrade --check      # 仅检查是否有新版本

skillctl list -g              # 查看本地全局已安装技能
skillctl list --remote        # 查看远端 index.yaml 中的全部技能目录
skillctl reindex              # 扫描远端 packages/*.tgz 自动重建修复 index.yaml
skillctl remove bark-notify -g # 卸载本地技能并清理关联 Agent 软链
skillctl agents               # 查看所有内置支持的 AI Agent、别名与探测状态
```

---

## 支持的 AI Coding Agents 矩阵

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

---

## 环境变量参考（CI / 无头 Linux 服务器）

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

## License

[MIT](./LICENSE)
