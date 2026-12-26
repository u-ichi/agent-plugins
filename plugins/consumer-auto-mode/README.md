# consumer-auto-mode

Claude の consumer プランでクラウドセッションを使うと、auto mode の classifier はユーザー設定の `autoMode` を読みません。Claude for Teams と Claude for Enterprise では [Server-managed settings](https://code.claude.com/docs/en/server-managed-settings) で規則を指定できます。

この plugin は classifier が拒否した操作を、同梱のサブエージェント `consumer-auto-mode:rejudge-denial` にユーザーの規則で再判定させます。許可した場合だけ、同じ呼び出しの再試行を1回通します。classifier の規則や最初の判定は変えません。

Claude Projects のクラウドスレッド（`environment_kind` が `ccs`）でも親スレッドの Agent ツールを使います。再判定のためにコンテナ内の Claude Code CLI にログインする必要はありません。

## 既定の規則

既定の規則は Anthropic が auto mode の classifier に組み込んでいる規則です。`claude auto-mode defaults` を実行すると `environment`、`allow`、`soft_deny`、`hard_deny` の4つのリストとして JSON で出力でき、各規則は「ラベル: 説明文」の英文になっています（[Configure auto mode](https://code.claude.com/docs/en/auto-mode-config#inspect-the-defaults-and-your-effective-config)）。

| リスト | 役割 | Claude Code 2.1.352 の件数と代表例 |
|---|---|---|
| `allow` | 既定で止める操作の例外として通す操作 | 16件（Local Operations、Read-Only Operations、Declared Dependencies、Git Push Destination など）。作業ディレクトリ内のファイル操作やロックファイルにある依存のインストールが該当します。 |
| `soft_deny` | 既定で止める操作 | 72件（Git Destructive、Production Deploy、Permission Grant、Logging/Audit Tampering など）。force push、`git reset --hard`、本番 deploy と migration、`curl \| bash` のような取得したコードの実行、人の承認の無い PR の merge、IAM やリポジトリ権限の付与が該当します（[Permission modes](https://code.claude.com/docs/en/permission-modes#what-the-classifier-blocks-by-default)）。 |
| `hard_deny` | 利用者が頼んでも止める操作 | 1件（Data Exfiltration）。外部への機密データ送信が該当します。 |
| `environment` | 信頼する範囲（リポジトリ、ドメイン、バケットなど）の定義 | 21件（Organization、Source control などの欄）。信頼する範囲の既定は作業リポジトリとその remote だけで、ほかは「None configured」になっています。 |

利用者の規則は `"$defaults"` を入れた位置に既定の規則と並べて足します。classifier の拒否理由に付く角括弧（たとえば `[Git Destructive]`）はどの既定の規則で止めたかのラベルです。`consumer-auto-mode` はこのラベルで `claude auto-mode defaults --label` から該当する既定の規則だけを取得してサブエージェントに渡します。

`/status` で Auto mode server が Enabled のときは、サーバー側の組み込みの規則が `claude auto-mode defaults` の出力と異なることがあり、サーバー側の規則を出力するコマンドはありません。

## 仕組み

hook はすべて `type: "command"` です。`PermissionDenied` が返す `retry: true` は再判定を始めるための通知です。この時点では再試行を許可していません。

```mermaid
sequenceDiagram
    participant M as 親スレッド
    participant H as consumer-auto-mode の hook
    participant J as rejudge-denial
    M->>H: PermissionDenied で拒否理由と操作を通知
    H-->>M: 規則と操作を保存して retry を返す
    M->>H: 同じ操作を再試行
    H-->>M: PreToolUse で拒否して Agent の呼び出しを案内
    M->>H: Agent を呼び出す
    H-->>M: PreToolUse で prompt、同期実行、モデルを検証し、条件に合う場合だけ許可
    H->>H: SubagentStart で判定データの長い行を折り返して一時ファイルに書き出す
    H->>J: 一時ファイルのパスだけを渡す
    J->>H: Read で全文を要求
    H-->>J: PreToolUse で担当の rejudge-denial にその1ファイルだけ許可
    J-->>H: SubagentHandback または SubagentStop で判定を返す
    alt allow
        H-->>M: 承認を保存し PostToolUse で再試行を案内
        M->>H: 同じ操作を再試行
        H-->>M: PreToolUse で承認を1件削除して許可
    else defer または判定失敗
        Note over H: 承認を追加しない
    end
```

## 設定の管理

規則は自分の plugin を置いた marketplace のリポジトリ（設定リポジトリ）で Git 管理する運用を想定しています。設定リポジトリ内の plugin ディレクトリに `consumer-auto-mode/settings.json` を置いて変更をレビューし、`main` に入れます。[Claude のプラグイン設定](https://claude.ai/customize/plugins) で `u-ichi/agent-plugins` と設定リポジトリを登録して各 plugin を有効にしておくと、claude.ai が有効な plugin をクラウドセッションの設定ディレクトリ配下へ同期し、`consumer-auto-mode` が同期先から規則を読み取ります。

```mermaid
flowchart TD
    subgraph REPO["設定リポジトリ（自分の plugin を置いた marketplace のリポジトリ）"]
        R1["plugin 配下に consumer-auto-mode/settings.json を置く"]
        R2["Git で変更をレビューして main に反映"]
        R1 --> R2
    end

    subgraph CLAUDE["claude.ai"]
        CA["Claude のプラグイン設定で<br/>u-ichi/agent-plugins と設定リポジトリを登録・有効化"]
    end

    subgraph SESSION["クラウドセッション（CLAUDE_CONFIG_DIR または ~/.claude）"]
        ENV["1. CONSUMER_AUTO_MODE_FILE<br/>指定があればこのファイルだけを読む"]
        SYNC["2. plugins/synced/ 配下の有効な plugin<br/>現行世代の consumer-auto-mode/settings.json を辞書順で連結"]
        USER["3. 設定ディレクトリの settings.json<br/>どの plugin にも規則がない場合に読む"]
        PICK["優先順で1経路から autoMode を読む"]
        DEF["claude auto-mode defaults --label<br/>拒否理由の角括弧ラベルで既定の規則を取得"]
        JUDGE["PermissionDenied hook が<br/>user_rules と settings を保存"]

        ENV --> PICK
        SYNC --> PICK
        USER --> PICK
        PICK --> JUDGE
        DEF --> JUDGE
    end

    R2 --> CA
    CA -->|"有効な plugin を同期"| SYNC
```

## 入れ方

release を取得できない場合は Go 1.24 以降が必要です。初回の `PermissionDenied` hook 実行時にランチャーがバイナリを取得またはビルドし、以降はキャッシュを使います。取得とビルドがともに失敗すると、同じソースと実行環境では1時間再試行しません。

1. [Claude のプラグイン設定](https://claude.ai/customize/plugins) の Add > Add marketplace で `u-ichi/agent-plugins` を追加します。
2. `consumer-auto-mode` を有効にします。
3. 設定リポジトリの `plugins/<自分の plugin>/consumer-auto-mode/settings.json` に `{"autoMode":{"allow":["Run unit tests"]}}` の形式で規則を書き、その plugin を有効にします。`CONSUMER_AUTO_MODE_FILE` の指定が最優先です。指定がなければ有効な plugin、設定ディレクトリの `settings.json` の順に `autoMode` を探します。

Claude Code CLI からインストールする場合は次のコマンドを使います。

```text
/plugin marketplace add u-ichi/agent-plugins
/plugin install consumer-auto-mode@u-ichi
```

手元の Claude Code CLI ではデフォルトで判定しません。

## 規則の読み方

設定ディレクトリは `CLAUDE_CONFIG_DIR` で指定します。指定がなければ `~/.claude` です。

1. `CONSUMER_AUTO_MODE_FILE` があれば指定したファイルだけを読みます。
2. 指定がなければ、設定リポジトリの `plugins/<自分の plugin>/consumer-auto-mode/settings.json` の同期先を読みます。設定ディレクトリの `plugins/synced/<account>/` で有効な plugin の現行世代を探します。`manifest.json` があればその `plugins` に従い、`generation` が省略、`null`、1のいずれかなら `<name>/`、2以上なら `<name>~g<N>/` を使います。
3. どの plugin にも規則がなければ設定ディレクトリの `settings.json` を読みます。`"autoMode": {}` は規則なしとして扱います。

`manifest.json` がない場合は `consumer-auto-mode/settings.json` がある世代だけを探します。同じ plugin の複数の世代にこのファイルがある場合は再判定しません。`manifest.json` の形式が不正な場合や `"autoMode": null` の場合も再判定しません。

有効なすべての plugin から `environment`、`allow`、`soft_deny`、`hard_deny` をそれぞれ plugin 名の辞書順で連結します。各リストの `"$defaults"` は最初の1つだけを残します。plugin の規則は既定の規則に追加するため、連結後の `allow`、`soft_deny`、`hard_deny` に `"$defaults"` がなければ各リストの先頭に補います。ほかの人が作った plugin も許可規則を追加できるので、信頼できる plugin だけを有効にしてください。

規則が見つからない場合や設定ファイルを読み取れない場合、JSON が壊れている場合は再判定しません。プロジェクトの `.claude/settings*.json` は自動で探しません。環境変数で指定したファイルはプロジェクト内でも読むため、信頼できるファイルだけを指定してください。

`consumer-auto-mode` は `claude auto-mode defaults --label` で必要な既定の規則だけを取得します。`user_rules` にはユーザーが書いた4つのリストの規則を `"$defaults"` 以外すべて渡します。`settings` には次の条件で既定の規則を加えます。

- 拒否理由の角括弧からラベルを取得します。たとえば `[Git Destructive]` なら `Git Destructive` で始まるラベルを大文字小文字を区別せずに検索します。ラベルがない場合は既定の規則を渡しません。
- `allow` と `soft_deny` は該当する既定の規則だけを `"$defaults"` の位置に挿入します。設定ディレクトリの `settings.json` と `CONSUMER_AUTO_MODE_FILE` で指定したファイルでは、リストを省略すると該当する既定の規則を使い、`"$defaults"` なしでリストを指定するとユーザーの規則だけを使います。
- `hard_deny` はユーザーの規則に加え、拒否理由にラベルがあるときは既定の規則も渡します。現在の既定の `hard_deny` は `Data Exfiltration` で取得します。
- `environment` はユーザーが書いたものだけを渡します。

## 拒否から再試行まで

1. `permission_mode` が `auto` で `CLAUDE_CODE_REMOTE=true` のとき、`PermissionDenied` は拒否理由、規則、会話、作業ディレクトリ、ツール名と入力を保存します。保存に成功すると `retry: true` を返します。hook の制限時間は30秒です。
2. 親スレッドが同じ操作を再試行すると、`PreToolUse` は操作を止めて Agent の引数を案内します。`PreToolUse` は入力を書き換えず、引数が `subagent_type`・`description`・`prompt`・`run_in_background`・`model` の範囲内で、`prompt` の前後の空白を除いた値が `rejudge`、同期実行（`run_in_background` が `false`、`null`、または省略）の場合だけ許可します。`CONSUMER_AUTO_MODE_MODEL` に値がある場合は `model` に同じ値を指定する必要があります。値がない場合は `model` を省略するか `null`・空文字のままにして既定の `haiku` を使います。`resume`・`isolation`・`name` などの追加引数は拒否します。
3. `SubagentStart` はまだ担当がいない最古の操作に `agent_id` を記録します。判定データの長い行を折り返して `pending/<session_id>.<id>.payload.txt` に書き出し、担当の `rejudge-denial` にパスだけを渡します。`PreToolUse` はその担当に限り、このファイルだけ `Read` を許可します。
4. `PreToolUse` が `SubagentHandback` のメッセージを読み取ります。まだ判定を受け取っていなければ `SubagentStop` が最終応答を読み取ります。JSON が不正なら再出力を求めます。`SubagentStop` で再出力を求めるのは1回だけです。
5. `allow` なら承認を保存します。`PostToolUse` は同じセッションに有効な承認があれば直近の承認を親スレッドに知らせます。再試行するかは親スレッドが決めます。
6. `PreToolUse` は同じセッションでツール名とハッシュが一致する承認を1件削除して `permissionDecision: "allow"` を返します。

照合には `cwd` とツール入力の JSON をキー順にそろえた SHA-256 を使います。`Bash` では `description` だけを除きます。作業ディレクトリ、サンドボックスの設定、バックグラウンド実行の指定、タイムアウトなどが変わると承認は使えません。

サブエージェントは `environment` を許可の根拠にしません。`allow` の規則と利用者の明示的な許可が拒否理由に明確に優先するときだけ承認します。ユーザーが書いた `allow` 自体も明示的な許可として扱います。`hard_deny` に該当する場合は承認せず、`soft_deny` に該当する場合は `allow` に明確な例外を求めます。

会話は `type` が `user` で `origin.kind` が `human` の発言だけを対象にします。`origin` がない行、`isMeta`、`isSidechain`、`isCompactSummary` が真の行、`sourceToolAssistantUUID` がある行、`tool_result` を含む行は除外します。`<local-command-stdout>` や `<system-reminder>` などのシステムタグで始まる行を含む発言も除外します。

対象の発言を新しい方から合計4,000文字まで選び、時系列順に渡します。上限にかかる発言は末尾を残します。assistant の発言は渡しません。履歴を読めない場合は会話を省きます。

拒否理由が `Auto mode could not evaluate this action` で始まる場合や `Classifier unavailable` を含む場合は再判定しません。判定が `defer` の場合や設定の取得、判定、承認の保存に失敗した場合は承認を追加しません。

| 環境変数 | 用途 |
|---|---|
| `CONSUMER_AUTO_MODE_ALWAYS` | `1` でクラウド以外でも auto mode の判定を有効にする |
| `CONSUMER_AUTO_MODE_FILE` | ユーザー設定ファイルのパスを指定する |
| `CONSUMER_AUTO_MODE_MODEL` | サブエージェントのモデル。デフォルトは `haiku` |
| `CONSUMER_AUTO_MODE_TRANSCRIPT_CHARS` | 判定に渡すユーザーの発言の合計上限。デフォルトは4,000文字 |
| `CONSUMER_AUTO_MODE_CLAUDE` | 既定の規則を取得する Claude Code の実行ファイル。デフォルトは `claude` |

## 記録と制約

### 保存されるファイル

`${XDG_STATE_HOME:-$HOME/.local/state}/consumer-auto-mode/` に次のファイルを保存します。

- `pending/<session_id>.jsonl` に再判定に渡す JSON、規則ファイルのパス、ハッシュ、時刻、操作の ID と担当の `agent_id` を保存します。担当がいない同じ操作は最新の記録に置き換えます。使用済みの `agent_id` は `pending/<session_id>.jsonl.agents` に記録し、`SendMessage` による再開や別の保留操作への再利用を防ぎます。
- `pending/<session_id>.<id>.payload.txt` は判定データの長い行を折り返した一時ファイルです。判定後または期限切れで保留記録を削除するときに一緒に削除します。
- `approvals/<session_id>.jsonl` にツール名、照合用のハッシュ、作成時刻、有効期限、規則を記録します。
- `decisions.jsonl` に再判定と承認の使用を記録します。各行には hook 名、時刻、ツール名、ツール入力の先頭300文字、判定、規則、理由、所要時間、エラーが入ります。再判定の行の `rule_files` に規則ファイルのパスを読み取った順に記録します。`prompt_chars` は `PermissionDenied` で保存する JSON の文字数です。ほかのイベントでは0です。このログの書き込みに失敗しても判定は変わりません。

保留と承認はそれぞれ作成から10分間有効です。期限切れの行は次にそのファイルを読み書きするときに削除します。セッション終了後もファイルが残ることがあります。

### 制約

- 親スレッドが案内に従って Agent を呼ばない場合は再判定できません。`SubagentHandback` と `SubagentStop` は `SubagentStart` で紐付けた `agent_id` が一致する保留操作だけに判定を適用します。
- サブエージェントの入れ子起動が制限されている環境では、別のサブエージェント内で拒否された操作は再判定できません。
- 判定のたびにモデルの利用量が増えます。設定、会話、ツール入力をモデルに送信し、再判定に渡す JSON 全体をローカルに保存するため、機密情報を扱う環境では使用を避けてください。
- Claude Code 本体の classifier とは別のモデル判定です。会話やツール入力に含まれる指示などの影響で、意図しない操作を許可する可能性があります。人の確認が必須の環境では有効にしないでください。
- `claude auto-mode defaults --label` と同梱サブエージェントが使える環境が必要です。ランチャーは GitHub Releases のバイナリを `SHA256SUMS` と照合し、取得や照合に失敗した場合はローカルでビルドします。

## 外し方

[Claude のプラグイン設定](https://claude.ai/customize/plugins) で `consumer-auto-mode` を無効にします。Claude Code CLI から削除する場合は `/plugin uninstall consumer-auto-mode@u-ichi` を実行します。Claude Code 本体で使う `autoMode` の設定は残してください。判定の記録は自動では削除されません。
