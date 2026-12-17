# apply-auto-mode-settings

Claude Code のクラウドセッションで `autoMode` の設定が反映されないときに使う plugin です。auto mode の classifier が拒否した操作を再判定し、承認した操作の再試行を10分以内に1回だけ許可します。

## 入れ方

release がない間は Go 1.24 以降が必要です。初回の `PermissionDenied` hook 実行時にランチャーが Go でバイナリをビルドし、以降はキャッシュを使います。

1. [Claude のプラグイン設定](https://claude.ai/customize/plugins) の Add > Add marketplace で `u-ichi/agent-plugins` を追加します。
2. `apply-auto-mode-settings` を有効にします。
3. クラウドセッションから読めるユーザー設定ファイルの `autoMode` に規則を書きます。既に規則があればそのまま使えます。

Claude Code CLI からインストールする場合は次のコマンドを使います。

```text
/plugin marketplace add u-ichi/agent-plugins
/plugin install apply-auto-mode-settings@u-ichi
```

手元の CLI ではデフォルトで判定しません。

## 規則の読み方

Claude Code 2.1.351 のクラウドセッションでは、ユーザーの `autoMode` に規則を追加しても `claude auto-mode config` が既定の規則だけを返すことがあります。この plugin はユーザー設定ファイルを直接読み、`claude auto-mode defaults --label` で必要な規則だけを取得します。

設定ファイルは次の順で1つだけ選びます。

1. `APPLY_AUTO_MODE_SETTINGS_FILE` があれば指定したファイル
2. `CLAUDE_CONFIG_DIR` があれば `$CLAUDE_CONFIG_DIR/settings.json`
3. どちらもなければ `$HOME/.claude/settings.json`

設定ファイルがない、読み取れない、JSON が壊れている、または `autoMode` がない場合は再判定しません。リポジトリ側で許可を追加できないように、プロジェクトの `.claude/settings*.json` は読みません。別のファイルを指定するときも、信頼できる場所に置いてください。

`user_rules` にはユーザーが書いた4つのリストの規則を `"$defaults"` 以外すべて渡します。`settings` には次の条件で既定の規則を加えます。

- 拒否理由の角括弧からラベルを取得します。たとえば `[Git Destructive]` なら `Git Destructive` で始まるラベルを大文字小文字を区別せずに検索します。ラベルがない場合は既定の規則を渡しません。
- `allow` と `soft_deny` は該当する既定の規則だけを `"$defaults"` の位置に挿入します。リストを省略した場合は該当する既定の規則を使い、`"$defaults"` なしで指定した場合はユーザーの規則だけを使います。
- `hard_deny` はユーザーの規則に加え、拒否理由にラベルがあるときは既定の規則も渡します。現在の既定の `hard_deny` は `Data Exfiltration` で取得します。
- `environment` はユーザーが書いたものだけを渡します。

## 拒否から再試行まで

1. classifier がツール呼び出しを拒否すると `PermissionDenied` が動きます。`permission_mode` が `auto` で `CLAUDE_CODE_REMOTE=true` のときに、拒否理由、規則、会話、ツール名と入力を、ツールを無効にした `claude -p` に渡します。
2. 判定が `allow` ならセッション別に承認を記録し、`retry: true` でモデルに再試行できると伝えます。最初の拒否は取り消されません。再試行するかはモデルが決めます。
3. モデルが再試行すると `PreToolUse` が同じセッションの承認を照合します。auto mode でツール名と入力が一致し、有効期限内なら承認を1件削除して `permissionDecision: "allow"` を返します。この照合では `claude` を呼びません。

`Bash` では `command` だけを照合するため、`description` などのほかの項目が変わっても一致します。ほかのツールでは入力全体の JSON をキー順にそろえて照合します。どちらも SHA-256 を使います。

判定モデルには `environment` を考慮し、`allow` の規則と会話中の明示的な依頼が拒否理由に明確に優先するときだけ承認するよう指示します。`hard_deny` に該当する場合は承認せず、`soft_deny` に該当する場合は `allow` に明確な例外を求めます。

会話はユーザーが書いた発言を新しい方から合計4,000文字まで選び、時系列順に渡します。上限にかかる発言は末尾を残します。これとは別に、拒否された呼び出しの直前にある assistant のテキスト1つを末尾から最大1,000文字渡します。`tool_result`、ツール呼び出しの要約、compact の要約は含めません。履歴を読めない場合は会話を省きます。

拒否理由が `Auto mode could not evaluate this action` で始まる場合や `Classifier unavailable` を含む場合は再判定しません。判定が `defer` の場合や設定の取得、判定、承認の保存に失敗した場合は再試行を促しません。

| 環境変数 | 用途 |
|---|---|
| `APPLY_AUTO_MODE_SETTINGS_ALWAYS` | `1` でクラウド以外でも auto mode の判定を有効にする |
| `APPLY_AUTO_MODE_SETTINGS_FILE` | ユーザー設定ファイルのパスを指定する |
| `APPLY_AUTO_MODE_SETTINGS_MODEL` | 判定モデル。デフォルトは `sonnet` |
| `APPLY_AUTO_MODE_SETTINGS_TRANSCRIPT_CHARS` | 判定に渡すユーザーの発言の合計上限。デフォルトは4,000文字 |
| `APPLY_AUTO_MODE_SETTINGS_TIMEOUT` | 判定の制限時間を秒単位で指定する。デフォルトは60秒。hook 全体の上限は90秒 |
| `APPLY_AUTO_MODE_SETTINGS_CLAUDE` | Claude Code の実行ファイル。デフォルトは `claude` |
| `APPLY_AUTO_MODE_SETTINGS_CHILD` | 再帰を防ぐために判定用の子プロセスが受け取る値。`1` のときは判定しない |

## 記録と制約

`${XDG_STATE_HOME:-$HOME/.local/state}/apply-auto-mode-settings/` に次のファイルを保存します。

- `approvals/<session_id>.jsonl` にツール名、照合用のハッシュ、作成時刻、有効期限、規則を記録します。
- `decisions.jsonl` に再判定と承認の使用を記録します。各行には hook 名、時刻、ツール名、ツール入力の先頭300文字、判定、規則、理由、所要時間、エラーが入ります。`prompt_chars` は `claude -p` に渡したシステムプロンプトと入力 JSON の合計文字数です。`PreToolUse` では0です。このログの書き込みに失敗しても判定は変わりません。

- 判定のたびにモデルの利用量が増えます。設定、会話、ツール入力をモデルに送信し、入力の一部をローカルに保存するため、機密情報を扱う環境では使用を避けてください。
- Claude Code 本体の classifier とは別のモデル判定です。会話やツール入力に含まれる指示などの影響で、意図しない操作を許可する可能性があります。人の確認が必須の環境では有効にしないでください。
- `claude auto-mode defaults --label` と `claude -p` が使える環境が必要です。ランチャーは GitHub Releases のバイナリを `SHA256SUMS` と照合し、取得や照合に失敗した場合はローカルでビルドします。

## 外し方

Claude のプラグイン設定で `apply-auto-mode-settings` を無効にします。CLI から削除する場合は `/plugin uninstall apply-auto-mode-settings@u-ichi` を実行します。Claude Code 本体で使う `autoMode` の設定は残してください。判定の記録は自動では削除されません。
