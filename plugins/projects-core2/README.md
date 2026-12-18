# projects-core2

`projects-core2` は、1つの設定リポジトリに置いた指示（`AGENTS.md` と任意の環境別 `AGENTS.claude.md`・`AGENTS.orca.md`）と plugin（skill・hook・output style）を、Claude Projects とローカルの [`orca-projects`](https://github.com/u-ichi/orca-projects) の両方へ継続的に反映する plugin である。

既存の `projects-core` をそのまま残した増設 plugin であり、Claude Projects の 16,000 文字上限検査・コーディネーターへの更新依頼・compact 後の復元を維持しながら、`orca-projects` への直接反映と 4 種類のエージェント（Claude Code・Codex・Antigravity・Pi）での初期指示差し込みと実行中の更新反映に対応する。

## 用語

| 用語 | 指すもの |
|---|---|
| 設定リポジトリ | 共通ルール・プロジェクト別指示・plugin を管理する GitHub リポジトリ。ひな形リポジトリ [`u-ichi/projects-core-config-template`](https://github.com/u-ichi/projects-core-config-template) から作成できる。 |
| プロジェクト指示 | 1つのプロジェクトに属するコーディネーターとスレッドが共通で従う指示全文。 |
| コーディネーター | プロジェクト全体の窓口とスレッド管理を担う会話（Claude Projects の project chat、または Orca の Bot）。 |
| スレッド | 1つの目的ごとに作業ツリーを持って調査・実装・PR 作成を進める会話（Claude Projects のスレッド、または Orca のセッション）。 |
| `原文:` 行 | 組み立てたプロジェクト指示の末尾に付く `原文: <owner>/<repo>@<sha>（...）` の行。反映元の commit と連結したファイル一覧を表す。 |
| 作業ツリーの紐付け | 作業ツリーの中に管理外のファイルを置かず、ホスト側の台帳で作業ツリーのパスとプロジェクト指示・skill ディレクトリを対応付ける仕組み。 |

## 対応する環境とエージェント

| 区分 | 対象 | 反映と会話への差し込みの仕組み |
|---|---|---|
| 運営基盤 | Claude Projects (`--target claude`) | `AGENTS.md` と `AGENTS.claude.md` を階層順に連結し、16,000 UTF-16 コード単位以下を検査してコーディネーターへ `update_project_settings` の依頼文を出す。`hook config-sync` が適用済み SHA を記録する。 |
| 運営基盤 | `orca-projects` (`--target orca`) | `AGENTS.md` と `AGENTS.orca.md` を階層順に連結し、UTF-8 バイト上限（デフォルト 65,536 バイト）を検査して `orca-projects project update-settings` を直接実行する（または依頼文を出して `record-applied` で記録する）。`AGENTS.md` が変わらない commit でも skill の更新があれば同期を呼ぶ。 |
| エージェント | Claude Code (`claude`) | `hooks/hooks.json`（`SessionStart`・`UserPromptSubmit`・`PreToolUse`・`PostToolUse`）でローカル作業ツリーの初期指示差し込み、実行中の指示・skill 更新反映、compact 後の全文復元と未添付 skill の通知を行う。 |
| エージェント | Codex (`codex`) | Claude Code と同じ `hooks/hooks.json` を読み込み、`SessionStart`・`UserPromptSubmit`・`PreToolUse`・`PostToolUse` で初期指示差し込み、実行中の更新反映、compact 後の復元を行う。 |
| エージェント | Antigravity (`agy`) | `hooks/antigravity-hooks.json` の `PreInvocation` hook で、初回ターンと `current.md` 更新時に `injectSteps` の `systemMessage` として最新のプロジェクト指示を差し込む。 |
| エージェント | Pi (`pi`) | `pi/projects-core2.ts` extension が作業ツリーの紐付けを解決し、`resources_discover` で `skillPaths` を追加し、`before_agent_start` で毎ターンの `systemPrompt` に `<projects-core2-instructions>` を反映する。 |

## 階層ごとの指示の組み立て

設定リポジトリでは、ルート・プロジェクトグループ（任意）・プロジェクトの各階層に共通の `AGENTS.md` と環境別の `AGENTS.claude.md`・`AGENTS.orca.md` を置ける。

`projects-core2` は対象ターゲット（`claude` または `orca`）に合わせて、次の順番で実在する空でないファイルを連結し、末尾に `原文:` 行を付ける。

1. `AGENTS.md`
2. `AGENTS.<target>.md`
3. `projects/<project-group>/AGENTS.md`
4. `projects/<project-group>/AGENTS.<target>.md`
5. `projects/<project-group>/<project>/AGENTS.md`
6. `projects/<project-group>/<project>/AGENTS.<target>.md`

環境で共通の運営ルールは `AGENTS.md` に1回だけ書き、ツール名や環境固有の制約だけを `AGENTS.claude.md`・`AGENTS.orca.md`（または skill の `references/`）に分けることで、二重管理を防げる。環境別ファイルを置かない既存の設定リポジトリもそのまま動く。

## 作業ツリーを汚さない紐付け

ローカルで動くエージェントのデーモンが起動時の一時環境変数を子プロセスへ引き継がない場合でも、hook と Pi extension には作業ディレクトリ（`cwd`）が渡る。

`projects-core2 bind-worktree` はシンボリックリンクを解決した正規化パスの SHA-256 をキーにして、`~/.local/share/orca-projects/worktree-bindings/<sha256>.json`（`ORCA_PROJECTS_DIR` または `PROJECTS_CORE2_BINDINGS_DIR` で変更可能）へ紐付け情報を保存する。

- 作業ツリーの中に設定ファイルを一切作らないため、`git status` が汚れない。
- エージェントが作業ツリーのサブディレクトリに移動してコマンドやツールを実行しても、親ディレクトリへさかのぼって同じ紐付けを解決する。
- Go バイナリ（Claude Code・Codex・Antigravity 用 hook）と TypeScript（`pi/projects-core2.ts`）が同じ正規化規則とハッシュ形式で同じ JSON を参照する。

## コマンド一覧

```sh
# 初期設定（Claude Projects）
projects-core2 init --repo <owner>/<name> --project projects/<dir> [--current <file>]

# 初期設定（orca-projects）
projects-core2 init --repo <owner>/<name> --project projects/<dir> --target orca --orca-project <name> [--current <file>]

# 設定リポジトリの main を反映
projects-core2 reflect [--orca-project <name>] [--request-only]

# 手動または依頼経由で適用した後に SHA を記録
projects-core2 record-applied [--orca-project <name>] [--file <path>]

# 前回反映から指示が変わっていないかを確認
# 「変わりなし」「変わった」「未設定」のいずれかを1行で出力する。
# 比較できないときは「失敗:」で始まる1行に理由を出す。
projects-core2 instructions-unchanged [--orca-project <name>] [ref]

# 全プロジェクトの指示サイズを事前検査
projects-core2 instruction-size [--repo <owner>/<name>] [--target claude|orca|all] [--orca-max-bytes <bytes>]

# 作業ツリーとプロジェクト指示・skill ルートの紐付け・確認・解除
projects-core2 bind-worktree --cwd <worktree> --instructions <current.md> [--skills-root <dir>] [--project <name>]
projects-core2 resolve-worktree --cwd <dir>
projects-core2 bind-worktree --unbind --cwd <worktree>

# 初期設定の解除
projects-core2 init --remove [--orca-project <name>]
```

## 導入方法

### Claude Projects

1. [`u-ichi/projects-core-config-template`](https://github.com/u-ichi/projects-core-config-template) から設定リポジトリを作成する。
2. `https://claude.ai/customize/plugins` で marketplace `u-ichi/agent-plugins` を追加し、`projects-core2` を有効にする（既存の `projects-core` とは同じプロジェクトで同時に有効にせず、移行するプロジェクトから切り替える）。
3. 対象プロジェクトの project chat で skill `config-sync` に従って `init` と `reflect` を実行する。

### Orca プロジェクト（`u-ichi/orca-projects`）

単独リポジトリ [`u-ichi/orca-projects`](https://github.com/u-ichi/orca-projects) と `u-ichi/agent-host` が入ったホストでは、設定リポジトリの `projects/<P>/settings.md` に `| Orca ホスト | <ホスト名> |` を追加して `main` に merge するだけで、定期同期（`agent-host setup apply`）が Bot の初回作成（`orca-projects project update-settings --ensure-bot --ensure-hourly`）、`projects-core2 init --target orca`、`projects-core2 reflect` まで無人で自動収束させる。以降も 15 分ごとのホスト同期と毎時の `orca-projects hourly precheck` が `projects-core2 reflect --orca-project <P>` を実行し、指示・skill・`SOUL.md` を最新に保つ。

### ローカルの 4 エージェント（Claude Code・Codex・Antigravity・Pi）

- Claude Code: plugin として有効にするか、`~/.claude/settings.json` の `hooks` に `hooks/hooks.json` の内容を登録する。
- Codex: `~/.codex/hooks.json` に `hooks/hooks.json` の `SessionStart`・`UserPromptSubmit`・`PreToolUse`・`PostToolUse` を登録する（`${CLAUDE_PLUGIN_ROOT}` は配置先パスに置き換える）。
- Antigravity: `~/.gemini/config/hooks.json`（または作業スペースの `.gemini/config/hooks.json`）に `hooks/antigravity-hooks.json` の `projects-core2` エントリ（`PreInvocation`）を登録する（`${PROJECTS_CORE2_ROOT}` は配置先パスに置き換える）。
- Pi: `pi/projects-core2.ts` を `~/.pi/agent/extensions/projects-core2.ts` に配置する。

## テスト

```sh
go -C plugins/projects-core2/go vet ./...
go -C plugins/projects-core2/go test ./...
python3 -m unittest discover -s plugins/projects-core2/tests -v
```

`tools/projects-core2` は Go ソースのハッシュに対応するバイナリをキャッシュまたは GitHub Releases から取得し、未公開の開発中はローカルの `go build` にフォールバックする。
