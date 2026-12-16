# orca-projects

`orca-projects` は、ローカルの Orca 上で Claude Projects と同じプロジェクト運営（コーディネーターと目的別スレッドの分業、プロジェクト指示と skill の共有、件名とチェックリストの管理、長時間ターンの完了監視、指定時刻の再開予約、毎時の定期処理）を提供する CLI・stdio MCP サーバー・常駐デーモンである。

コーディネーター（Orca Bot）とスレッド（Orca の chat または terminal セッション）の両方で、`claude`（Claude Code）・`codex`（Codex）・`antigravity`（`agy`）・`pi` の 4 エージェントすべてに対応する。設定リポジトリからの継続的な指示・skill 同期は `u-ichi/agent-plugins` の `projects-core2` が担い、ホスト上の初回作成と継続メンテナンスは `u-ichi/agent-host` の `agent-host setup` が無人で自動収束させる。

## 構成

- `orca-projects`: CLI および標準 stdio MCP サーバー（`orca-projects mcp`）
- `orca-projectsd`: スレッドの状態遷移監視（600 秒を超える長時間ターンの完了・停止検知とコーディネーターへの連絡）および時刻指定の再開予約（`schedule_wakeup`）を実行する常駐デーモン

## 台帳と URI 形式

- ルートディレクトリ: `$ORCA_PROJECTS_DIR`（未設定時は `$HOME/.local/share/orca-projects`）
- プロジェクト URI: `orca://project/<project>`
- スレッド URI: `orca://project/<project>/thread/<thread>`
- 作業ツリーの紐付け: `$ORCA_PROJECTS_DIR/worktree-bindings/<sha256>.json`（`projects-core2` と共通形式。作業ツリー内に管理外ファイルを作らない）

## プロジェクトと Bot の無人作成・継続同期

新しいプロジェクトの追加や設定変更で、人が GUI の `Orca.app` から手動で Bot を作成したり初期設定コマンドを手で実行したりする必要はない。

1. 設定リポジトリ（`u-ichi/projects-core-config`）の `projects/<project>/settings.md` に `| Orca ホスト | <host> |`（任意で `| Orca エージェント | <agent> |`）を書いて `main` へ merge すると、対象ホストの定期同期（`agent-host setup apply`）が検知して `orca-projects project update-settings --ensure-bot --ensure-hourly`、`projects-core2 init`、`projects-core2 reflect` を自動実行する。
2. `--ensure-bot` は Orca のデータディレクトリにある `orca-runtime.json` の Unix ドメインソケットへ JSON-RPC で直接接続する（Orca が未起動なら `orca open` で自動起動して待機する）。対象 Bot が未作成なら `bots.create`（`takingOver: true`・`permissionMode: "full-access"`）で即座に作成し、既存なら `bots.update`（およびモデル・`effort` 指定時の `orca bot set`）で冪等に更新する。
3. Bot フォルダ（標準データディレクトリ利用時は `~/.orca/bots/<folder>`、カスタム `ORCA_USER_DATA_PATH` 利用時は `<userData>/bots/<folder>`）に対し、事前結合済みのコーディネーター実行バンドルを `SOUL.md` へ書き込み、`.orca/bot-tools.json` に標準 MCP サーバー（`orca-projects`・`publicar_u-kt_com`・`publicar_clinial_co_jp`）を既存の OAuth 設定（`tazuna` 等）を保ったまま同期し、`worktree-bindings/<sha256>.json` を登録する。
4. `--ensure-hourly` は Bot の Look Around を無効化したうえで、毎時の Orca 自動化 `毎時の処理 (<project>)`（`--precheck "orca-projects hourly precheck --project <project>"`）を作成・更新する。非 5 時台は LLM を起動せず `projects-core2 reflect` による指示・skill 同期のみを行い、JST 5 時台または `reflect` 失敗時だけ Bot を起動する。
5. 自動作成直後で人が一度も GUI で開いていない Bot へ通知を送る場合も、`ResolveBotChatSessionID` が Unix ソケット JSON-RPC の `bots.chat.open` で Home Chat セッションを自動作成して配信する。

## 主なコマンド

```sh
# プロジェクト登録・Bot 無人作成・毎時自動化の収束（新規作成と既存更新の両方で冪等に動作する）
orca-projects project update-settings --project dashboard --title "タスク管理" --config-repo u-ichi/projects-core-config --config-project-dir projects/dashboard --bot dashboard --coordinator-agent claude --default-thread-agent claude --default-repo projects-core-config --ensure-bot --ensure-hourly

# 標準 model / effort と 4 エージェント別既定値の設定
orca-projects project update-settings --project dashboard --default-thread-agent codex --default-thread-model gpt-6.3-astra --default-thread-effort high --agent-default codex=gpt-6.3-astra:high --agent-default claude=claude-opus-5-5:medium --agent-default antigravity=gemini-4-neon:high --agent-default pi=openai-codex/gpt-6-astra:high

# 指示ファイルと skill の反映（projects-core2 reflect から自動で呼ばれる）
orca-projects project update-settings --project dashboard --instructions-file /path/to/next.md --config-repo-dir /path/to/projects-core-config --sha 0904429

# スレッド起動・現在スレッド逆引き・状態更新・連絡（claude / codex / agy / pi 対応）
orca-projects thread start --project dashboard --title "Orca URI 対応" --repo projects-core-config --agent claude --prompt "仕様を確認して実装する"
orca-projects thread current --cwd "$PWD" --json
orca-projects thread list --project dashboard --json
orca-projects thread read --project dashboard --thread <threadId-or-URI> --json
orca-projects thread message --project dashboard --thread <threadId-or-URI> --message "CI 結果を確認してください"
orca-projects thread rename --project dashboard --thread <threadId-or-URI> --title "Orca URI 対応" --status-prefix "[レビュー待ち]"
orca-projects thread checklist --project dashboard --thread <threadId-or-URI> --items-json '[{"id":"1","title":"実装","status":"done"}]'
orca-projects thread close --project dashboard --thread <threadId-or-URI>
orca-projects open orca://project/dashboard/thread/<threadId>

# 毎時の処理（Orca 自動化の登録と precheck ゲート）
orca-projects hourly ensure --project dashboard
orca-projects hourly precheck --project dashboard
orca-projects hourly status --project dashboard

# 指定時刻の再開予約（send_later / check_at 相当）
orca-projects wakeup schedule --project dashboard --target coordinator --at 2026-12-16T21:00:00+09:00 --subject "CI 再確認" --message "PR の状態を確認する"

# 標準 MCP サーバー起動（Orca Bot や各エージェントの MCP 設定に登録する）
orca-projects mcp

# 常駐監視・スケジューラ起動
orca-projectsd --interval 5s --long-turn-threshold 600s
```

## 外部からの通知

`orca-projects thread message --project dashboard --to-coordinator --message '確認をお願いします' --json` で送信元のスレッドを指定せず Bot に連絡できる。送信元の Terminal が無いことを Orca が返した場合は Home Chat（未作成時は `bots.chat.open` で自動作成）へ送る。通常の Chat には `--to-coordinator` の代わりに `--thread <id>` を指定する。

`mail.request_id` が返ったときは同じ環境の `orca agent wait <request-id> --json` でターンの終了を確認する。受付だけでは応答の成功と判定しない。

## 検査とテスト

```sh
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./...
```
