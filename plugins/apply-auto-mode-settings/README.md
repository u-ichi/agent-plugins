# apply-auto-mode-settings

Claude Code のクラウドセッションで `autoMode` の設定が反映されないときに使う plugin です。auto mode で許可画面が出る直前に `PermissionRequest` hook が設定と直近の会話を照合します。判定が `allow` の場合だけ許可画面を省略します。

## 入れ方

1. [Claude のプラグイン設定](https://claude.ai/customize/plugins) の Add > Add marketplace で `u-ichi/agent-plugins` を追加します。
2. `apply-auto-mode-settings` を有効にします。
3. クラウドセッションから読める `~/.claude/settings.json` の `autoMode` に規則を書きます。既に規則があればそのまま使えます。`claude auto-mode config` で既定の規則と合わせた設定を確認してください。

Claude Code CLI からインストールする場合は次のコマンドを使います。

```text
/plugin marketplace add u-ichi/agent-plugins
/plugin install apply-auto-mode-settings@u-ichi
```

手元の CLI ではデフォルトで判定しません。

## 許可の条件

`permission_mode` が `auto` で `CLAUDE_CODE_REMOTE=true` のときに動きます。hook は `claude auto-mode config` の出力、直近の会話、ツール名と入力を、ツールを無効にした `claude -p` に渡します。会話は履歴ファイルの末尾 4 MiB に含まれるユーザーと assistant の発言から最大20,000文字を使います。履歴を読めない場合は会話を省きます。

モデルには `environment` を考慮し、`allow` の規則に該当する操作か、ユーザーが明示的に依頼した操作だけを許可するよう指示します。`hard_deny` に該当する場合は許可しません。`soft_deny` に該当する場合は `allow` に明確な例外が必要です。

モデルが `defer` を返した場合や、設定の取得、判定、応答の解析に失敗した場合は許可画面に任せます。hook が `deny` を返すことはありません。

| 環境変数 | 用途 |
|---|---|
| `APPLY_AUTO_MODE_SETTINGS_ALWAYS` | `1` でクラウド以外でも auto mode の判定を有効にする |
| `APPLY_AUTO_MODE_SETTINGS_MODEL` | 判定モデル。デフォルトは `haiku` |
| `APPLY_AUTO_MODE_SETTINGS_TIMEOUT` | 判定の制限時間を秒単位で指定する。デフォルトは60秒。hook 全体の上限は90秒 |
| `APPLY_AUTO_MODE_SETTINGS_CLAUDE` | Claude Code の実行ファイル。デフォルトは `claude` |
| `APPLY_AUTO_MODE_SETTINGS_CHILD` | 再帰を防ぐために判定用の子プロセスが受け取る値。`1` のときは判定しない |

## 記録と制約

判定ごとに `${XDG_STATE_HOME:-$HOME/.local/state}/apply-auto-mode-settings/decisions.jsonl` に時刻、ツール名、ツール入力の先頭300文字、判定、規則、理由、所要時間、エラーを記録します。記録に失敗しても判定は変わりません。

- 判定のたびにモデルの利用量が増えます。設定、会話、ツール入力をモデルに送信し、入力の一部をローカルに保存するため、機密情報を扱う環境では使用を避けてください。
- Claude Code 本体の classifier とは別のモデル判定です。会話やツール入力に含まれる指示などの影響で、意図しない操作を許可する可能性があります。人の確認が必須の環境では有効にしないでください。
- `PermissionRequest` が発生しない操作は対象外です。`claude auto-mode config` と `claude -p` が使える環境が必要です。初回は GitHub Releases からバイナリを取得して `SHA256SUMS` と照合します。取得や照合に失敗した場合は Go 1.24 以降でローカルビルドします。

## 外し方

Claude のプラグイン設定で `apply-auto-mode-settings` を無効にします。CLI から削除する場合は `/plugin uninstall apply-auto-mode-settings@u-ichi` を実行します。Claude Code 本体で使う `autoMode` の設定は残してください。判定の記録は自動では削除されません。
