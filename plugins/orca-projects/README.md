# orca-projects

`orca-projects` は、ローカルの Orca 上で Claude Projects と同じプロジェクト運営体験（コーディネーターと目的別スレッドの分業、プロジェクト指示と skill の共有、件名とチェックリストの管理、長時間ターンの完了監視、指定時刻の再開予約）を提供する CLI・stdio MCP サーバー・常駐デーモンである。

コーディネーター（Orca Bot）とスレッド（Orca の chat または terminal セッション）の両方で、`claude`（Claude Code）・`codex`（Codex）・`antigravity`（`agy`）・`pi` の 4 エージェントすべてに対応する。設定リポジトリからの継続的な指示・skill 同期は `u-ichi/agent-plugins` の `projects-core2` が担い、`orca-projects` はプロジェクト台帳・専用作業ツリーの準備・スレッド起動と連絡・常駐監視を担う。

## 構成

- `orca-projects`: CLI および標準 stdio MCP サーバー（`orca-projects mcp`）
- `orca-projectsd`: スレッドの状態遷移監視（600 秒を超える長時間ターンの完了・停止検知とコーディネーターへの連絡）および時刻指定の再開予約（`schedule_wakeup`）を実行する常駐デーモン

## 台帳と URI 形式

- ルートディレクトリ: `$ORCA_PROJECTS_DIR`（未設定時は `$HOME/.local/share/orca-projects`）
- プロジェクト URI: `orca://project/<project>`
- スレッド URI: `orca://project/<project>/thread/<thread>`
- 作業ツリーの紐付け: `$ORCA_PROJECTS_DIR/worktree-bindings/<sha256>.json`（`projects-core2` と共通形式。作業ツリー内に管理外ファイルを作らない）

## 主なコマンド

```sh
# プロジェクト登録と設定更新（標準 model / effort と 4 エージェント別既定値も設定可能）
orca-projects project create --project dashboard --title "タスク管理" --config-repo u-ichi/projects-core-config --config-project-dir projects/dashboard --bot dashboard --coordinator-agent codex --default-thread-agent codex --default-thread-model gpt-6.3-astra --default-thread-effort high --agent-default codex=gpt-6.3-astra:high --agent-default claude=claude-opus-5-5:medium --agent-default antigravity=gemini-4-neon:high --agent-default pi=openai-codex/gpt-6-astra:high --default-repo projects-core-config
orca-projects project update-settings --project dashboard --instructions-file /path/to/next.md --config-repo-dir /path/to/projects-core-config --sha 1234abc

# スレッド起動・現在スレッド逆引き・状態更新・連絡（claude / codex / agy / pi 対応）
orca-projects thread start --project dashboard --title "Orca URI 対応" --repo tazuna --agent pi --prompt "仕様を確認して実装する"
orca-projects thread current --cwd "$PWD" --json
orca-projects thread list --project dashboard --json
orca-projects thread read --project dashboard --thread <threadId-or-URI> --json
orca-projects thread message --project dashboard --thread <threadId-or-URI> --message "CI 結果を確認してください"
orca-projects thread rename --project dashboard --thread <threadId-or-URI> --title "Orca URI 対応" --status-prefix "[レビュー待ち]"
orca-projects thread checklist --project dashboard --thread <threadId-or-URI> --items-json '[{"id":"1","title":"実装","status":"done"}]'
orca-projects thread close --project dashboard --thread <threadId-or-URI>
orca-projects open orca://project/dashboard/thread/<threadId>

# 毎時の処理（skill「hourly-run」相当：Orca 自動化の登録と precheck ゲート）
orca-projects hourly ensure --project dashboard
orca-projects hourly precheck --project dashboard
orca-projects hourly status --project dashboard

# 指定時刻の再開予約（send_later / check_at 相当）
orca-projects wakeup schedule --project dashboard --target coordinator --at 2026-12-15T10:00:00+09:00 --subject "CI 再確認" --message "PR の状態を確認する"

# 標準 MCP サーバー起動（Orca Bot や各エージェントの MCP 設定に登録する）
orca-projects mcp

# 常駐監視・スケジューラ起動
orca-projectsd --interval 5s --long-turn-threshold 600s
```

## 外部からの通知

`orca-projects thread message --project dashboard --to-coordinator --message '確認をお願いします' --json` で送信元のスレッドを指定せず Bot に連絡できる。送信元の Terminal が無いことを Orca が返した場合だけ Home Chat に送る。通常の Chat には `--to-coordinator` の代わりに `--thread <id>` を指定する。

`mail.request_id` が返ったときは同じ環境の `orca agent wait <request-id> --json` でターンの終了を確認する。受付だけでは応答の成功と判定しない。

## 検査とテスト

```sh
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./...
```
