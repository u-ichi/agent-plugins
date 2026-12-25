# consumer-auto-mode

Claude の consumer プラン（Free・Pro・Max・Ultra）のクラウドセッションでは、auto mode 自体は使えますが、自分の `autoMode` の規則を auto mode の classifier の判定に使う手段がありません。クラウドセッションで classifier に `autoMode` の規則を渡せるのは、Claude for Teams と Claude for Enterprise だけが使える [Server-managed settings](https://code.claude.com/docs/en/server-managed-settings) に限られます。consumer プランではユーザー設定（`~/.claude/settings.json`）に `autoMode` の規則を書いても classifier は読まず、機能しません。

`consumer-auto-mode` は consumer プランのクラウドセッションでも自分の `autoMode` の規則を判定に使うための plugin です。自分の設定リポジトリで規則を管理し、classifier が既定の規則で拒否した操作をその規則で判定し直し、許可した再試行を1回だけ通します。classifier そのものの判定や既定の規則は変えません。

| 区分 | consumer プランのクラウドセッションでの動作と範囲 |
|---|---|
| 標準の auto mode でできること | auto mode 自体は使え、classifier が Anthropic 組み込みの既定の規則で各操作を判定します。作業ディレクトリ内のファイル操作、宣言済み依存のインストール、作業リポジトリへの push のように既定の規則が通す操作は確認なしで進み、force push、本番 deploy、人の承認の無い PR の merge のように既定の規則が止める操作は止まります。 |
| 標準の auto mode でできないこと | 自分の `autoMode`（`environment`・`allow`・`soft_deny`・`hard_deny`）を足して classifier の判定を変えることはできません。自分のリポジトリで事前に許可済みの本番 deploy や force push を `allow` に書いても、classifier は既定の規則で止め続けます。Claude for Teams と Claude for Enterprise は [Server-managed settings](https://code.claude.com/docs/en/server-managed-settings) で `autoMode` を渡して判定を変えられます。 |
| `consumer-auto-mode` が足すこと | classifier が操作を止めた後に、設定リポジトリの `autoMode` と既定の規則を判定モデルに渡して判定し直し、許可なら同じ呼び出しの再試行を1回だけ通します。classifier そのものの判定や既定の規則は変えません。 |

```mermaid
flowchart LR
    subgraph TE["Claude for Teams・Claude for Enterprise"]
        TE_S["Server-managed settings の autoMode"] --> TE_C["classifier が規則を読んで判定"]
        TE_C --> TE_R["規則どおりに許可"]
    end

    subgraph CN["consumer プラン（plugin なし）"]
        CN_S["ユーザー設定の autoMode<br/>（~/.claude/settings.json）"] -.->|"読まれない"| CN_C["classifier が Anthropic 組み込みの<br/>既定の規則だけで判定"]
        CN_C --> CN_R["既定の規則で拒否される"]
    end

    subgraph CP["consumer プラン（consumer-auto-mode あり）"]
        CP_C["classifier が Anthropic 組み込みの<br/>既定の規則で拒否"] --> CP_PD["PermissionDenied hook が<br/>設定リポジトリの規則で判定し直す"]
        CP_S["設定リポジトリの autoMode"] --> CP_PD
        CP_PD --> CP_PT["許可なら PreToolUse hook が<br/>再試行を1回だけ通す"]
    end
```

## 既定の規則

既定の規則は Anthropic が auto mode の classifier に組み込んでいる規則です。`claude auto-mode defaults` を実行すると `environment`、`allow`、`soft_deny`、`hard_deny` の4つのリストとして JSON で出力でき、各規則は「ラベル: 説明文」の英文になっています（[Configure auto mode](https://code.claude.com/docs/en/auto-mode-config#inspect-the-defaults-and-your-effective-config)）。

| リスト | 役割 | Claude Code 2.1.352 の件数と代表例 |
|---|---|---|
| `allow` | 既定で止める操作の例外として通す操作 | 16件（Local Operations、Read-Only Operations、Declared Dependencies、Git Push Destination など）。作業ディレクトリ内のファイル操作やロックファイルにある依存のインストールが該当します。 |
| `soft_deny` | 既定で止める操作 | 72件（Git Destructive、Production Deploy、Permission Grant、Logging/Audit Tampering など）。force push、`git reset --hard`、本番 deploy と migration、`curl \| bash` のような取得したコードの実行、人の承認の無い PR の merge、IAM やリポジトリ権限の付与が該当します（[Permission modes](https://code.claude.com/docs/en/permission-modes#what-the-classifier-blocks-by-default)）。 |
| `hard_deny` | 利用者が頼んでも止める操作 | 1件（Data Exfiltration）。外部への機密データ送信が該当します。 |
| `environment` | 信頼する範囲（リポジトリ、ドメイン、バケットなど）の定義 | 21件（Organization、Source control などの欄）。信頼する範囲の既定は作業リポジトリとその remote だけで、ほかは「None configured」になっています。 |

利用者の規則は `"$defaults"` を入れた位置に既定の規則と並べて足します。classifier の拒否理由に付く角括弧（たとえば `[Git Destructive]`）はどの既定の規則で止めたかのラベルです。`consumer-auto-mode` はこのラベルで `claude auto-mode defaults --label` から該当する既定の規則だけを取得して判定モデルに渡します。

`/status` で Auto mode server が Enabled のときは、サーバー側の組み込みの規則が `claude auto-mode defaults` の出力と異なることがあり、サーバー側の規則を出力するコマンドはありません。

## 仕組み

公式ドキュメントの [Configure auto mode](https://code.claude.com/docs/en/auto-mode-config) では、classifier に `autoMode` を渡す場所として `~/.claude/settings.json`、Server-managed settings、`--settings` フラグ、Agent SDK のインライン JSON を挙げており、プロジェクトの `.claude/settings.json` は読みません。[Claude Code on the web](https://code.claude.com/docs/en/claude-code-on-the-web) にはクラウドセッションの設定に `autoMode` を書く方法の記載がありません。Claude Code 2.1.351 のクラウドセッションでは、ユーザーの `autoMode` に規則を追加しても `claude auto-mode config` が既定の規則だけを返し、追加した規則は classifier の判定に反映されません。そのため `consumer-auto-mode` は設定ファイルを直接読み、`PermissionDenied` hook と `PreToolUse` hook の2段階で再判定と再試行の許可を行います。

```mermaid
sequenceDiagram
    participant M as Claude Code
    participant C as classifier
    participant PD as PermissionDenied hook
    participant J as 判定コマンド
    participant S as セッション別の承認記録
    participant PT as PreToolUse hook

    M->>C: ツール呼び出し
    C-->>M: 拒否（最初の拒否は取り消されない）
    M->>PD: PermissionDenied 発火（auto mode かつ CLAUDE_CODE_REMOTE=true）
    Note over PD,J: consumerAutoModeJudge の指定がなければ claude -p
    PD->>J: 指定時は標準入力に instructions・schema・input を渡す
    J-->>PD: 標準出力から decision・rule・reason を読む
    alt 判定が allow
        Note over PD,S: Bash は description と先頭の TRACEPARENT・TRACESTATE の export 1つを除く
        PD->>S: 承認を記録（ツール名・SHA-256・有効期限）
        PD-->>M: retry: true を返す
        Note over M: 再試行するかはモデルが決める
        M->>PT: 同じツール呼び出しを再試行
        PT->>S: 同じ条件でツール名・SHA-256・有効期限を照合
        S-->>PT: 一致（承認を1件削除）
        PT-->>M: permissionDecision: "allow" を返す（claude は呼ばない）
    else 判定が defer または失敗
        PD-->>M: 再試行を促さない
    end
```

## 設定の管理

規則は自分の plugin を置いた marketplace のリポジトリ（設定リポジトリ）で Git 管理する運用を想定しています。設定リポジトリ内の plugin ディレクトリに `consumer-auto-mode/settings.json` を置いて変更をレビューし、`main` に入れます。[Claude のプラグイン設定](https://claude.ai/customize/plugins) で `u-ichi/agent-plugins` と設定リポジトリを登録して各 plugin を有効にしておくと、claude.ai が有効な plugin をクラウドセッションの設定ディレクトリ配下へ同期し、`consumer-auto-mode` が同期先から規則を読み取ります。

```mermaid
flowchart TD
    subgraph REPO["設定リポジトリ（自分の plugin を置いた marketplace のリポジトリ）"]
        R1["plugin 配下に consumer-auto-mode/settings.json を配置"]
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
        PICK["優先順で1経路から autoMode と<br/>consumerAutoModeJudge を読む"]
        DEF["claude auto-mode defaults --label<br/>拒否理由の角括弧ラベルで既定の規則を取得"]
        JUDGE["PermissionDenied hook が<br/>user_rules と settings を判定コマンドへ渡す"]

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
3. どの plugin にも規則がなければ設定ディレクトリの `settings.json` を読みます。`autoMode` がない場合、`"autoMode": {}` の場合、`"autoMode": {"allow": []}` のように空の配列しかない場合は規則なしとして扱います。

どの設定ファイルでも `autoMode` と同じ階層に `consumerAutoModeJudge` を指定できます。値は判定コマンドの実行ファイルのパスです。相対パスはその設定ファイルがあるディレクトリから解決します。

判定コマンドだけを指定する plugin も使えます。どの plugin にも規則がない場合は、その判定コマンドに設定ディレクトリの `settings.json` から読み取った規則を渡します。

```json
{
  "autoMode": {"allow": ["Run unit tests"]},
  "consumerAutoModeJudge": "./judge"
}
```

指定がなければ `claude -p` を使います。複数の有効な plugin が指定すると、判定を `defer` にして `decisions.jsonl` の `error` に理由を記録します。判定コマンドは会話やツール入力を受け取り、操作を許可できます。設定ファイルと実行ファイルの両方を確認してください。

`consumerAutoModeJudge` を指定した場合は、その判定コマンドが判定に使うモデルを決めます。`CONSUMER_AUTO_MODE_MODEL` は `claude -p` を使うときだけ有効です。

`manifest.json` がない場合は `consumer-auto-mode/settings.json` がある世代だけを探します。同じ plugin の複数の世代にこのファイルがある場合は再判定しません。`manifest.json` の形式が不正な場合や `"autoMode": null` の場合も再判定しません。

有効なすべての plugin から `environment`、`allow`、`soft_deny`、`hard_deny` をそれぞれ plugin 名の辞書順で連結します。各リストの `"$defaults"` は最初の1つだけを残します。plugin の規則は既定の規則に追加するため、連結後の `allow`、`soft_deny`、`hard_deny` に `"$defaults"` がなければ各リストの先頭に補います。ほかの人が作った plugin も許可規則を追加できるので、信頼できる plugin だけを有効にしてください。

規則が見つからない場合や設定ファイルを読み取れない場合、JSON が壊れている場合は再判定しません。プロジェクトの `.claude/settings*.json` は自動で探しません。環境変数で指定したファイルはプロジェクト内でも読むため、信頼できるファイルだけを指定してください。

`consumer-auto-mode` は `claude auto-mode defaults --label` で必要な既定の規則だけを取得します。`user_rules` にはユーザーが書いた4つのリストの規則を `"$defaults"` 以外すべて渡します。`settings` には次の条件で既定の規則を加えます。

- 拒否理由の角括弧からラベルを取得します。たとえば `[Git Destructive]` なら `Git Destructive` で始まるラベルを大文字小文字を区別せずに検索します。ラベルがない場合は既定の規則を渡しません。
- `allow` と `soft_deny` は該当する既定の規則だけを `"$defaults"` の位置に挿入します。設定ディレクトリの `settings.json` と `CONSUMER_AUTO_MODE_FILE` で指定したファイルでは、リストを省略すると該当する既定の規則を使い、`"$defaults"` なしでリストを指定するとユーザーの規則だけを使います。
- `hard_deny` はユーザーの規則に加え、拒否理由にラベルがあるときは既定の規則も渡します。現在の既定の `hard_deny` は `Data Exfiltration` で取得します。
- `environment` はユーザーが書いたものだけを渡します。

## 拒否から再試行まで

1. classifier がツール呼び出しを拒否すると `PermissionDenied` hook が動きます。`permission_mode` が `auto` で `CLAUDE_CODE_REMOTE=true` のときに、空の一時ディレクトリで `CONSUMER_AUTO_MODE_CHILD=1` を設定して判定コマンドを起動します。`consumerAutoModeJudge` で指定したコマンドには引数を渡しません。指定がなければ `claude -p` に `--safe-mode` を付け、ツールを無効にして起動します。
2. 判定が `allow` ならセッション別に承認を記録し、`retry: true` でモデルに再試行できると伝えます。最初の拒否は取り消されません。再試行するかはモデルが決めます。
3. モデルが再試行すると `PreToolUse` hook が同じセッションの承認を照合します。auto mode でツール名と入力が一致し、有効期限内なら承認を1件削除して `permissionDecision: "allow"` を返します。この照合では `claude` を呼びません。

指定した判定コマンドの標準入力には次の項目を持つ JSON オブジェクトを渡します。

- `instructions` は判定の指示を記した文字列です。
- `schema` は判定結果の JSON Schema オブジェクトです。
- `input` は `claude -p` の標準入力と同じ JSON オブジェクトです。`reason`、`settings`、`user_rules`、`conversation`、`cwd`、`tool_name`、`tool_input` を含みます。

標準出力には `{"decision":"allow","rule":"Run unit tests","reason":"requested"}` のように JSON オブジェクトを1つだけ返してください。全項目が文字列で、`decision` は `allow` または `defer` です。項目の過不足、不正な JSON、終了コードが0以外の場合、時間切れは `defer` として扱います。

照合には `cwd` とツール入力の JSON をキー順にそろえた SHA-256 を使います。`Bash` では拒否時と再試行時のそれぞれで `description` と `command` の先頭にある次の形式の `export` を1つだけ除きます。

```text
export TRACEPARENT=00-<32桁の16進数>-<16桁の16進数>-0[01] TRACESTATE=<値>; <コマンド>
```

`0[01]` は `00` または `01` です。`TRACESTATE` の値は半角英数字と `_.:,=@/+-` のみで1文字以上とし、末尾のセミコロン直後の半角スペース1つまでを除きます。片方にしかこの `export` がなくても照合できます。残りのコマンドが1文字でも違う場合や、作業ディレクトリ、サンドボックスの設定、バックグラウンド実行の指定、タイムアウトなどが変わる場合は承認を使えません。

判定コマンドに渡す `Bash` の `tool_input` からも、同じ形式の `export` を先頭から1つだけ除きます。ほかの変数の `export` と `description` は判定に渡します。

判定モデルには、利用者の `allow` の規則に該当する操作は会話中の依頼がなくても許可するよう指示します。該当する規則が1つあれば、既定の `soft_deny` と拒否理由より優先します。別の事例に対する範囲の狭い規則があっても、その許可の範囲は変わりません。

連結したコマンドは1つずつ判定します。`allow` の規則にも利用者の直接の依頼にも該当しない操作が1つでもあれば、全体を `defer` にします。`environment` を考慮しても `hard_deny` に該当する場合や判断に迷う場合も `defer` にします。

会話は `type` が `user` で `origin.kind` が `human` の発言だけを対象にします。`origin` がない行、`isMeta`、`isSidechain`、`isCompactSummary` が真の行、`sourceToolAssistantUUID` がある行、`tool_result` を含む行は除外します。`<local-command-stdout>` や `<system-reminder>` などのシステムタグで始まる行を含む発言も除外します。

対象の発言を新しい方から合計4,000文字まで選び、時系列順に渡します。上限にかかる発言は末尾を残します。assistant の発言は渡しません。履歴を読めない場合は会話を省きます。

拒否理由が `Auto mode could not evaluate this action` で始まる場合や `Classifier unavailable` を含む場合は再判定しません。判定が `defer` の場合や設定の取得、判定、承認の保存に失敗した場合は再試行を促しません。

再判定の対象なのに規則が1つもない場合は、設定ファイルがないときも `no rules found` を記録して通知します。設定の読み取り、再判定、承認の保存に失敗した場合も通知します。設定ファイルを読めない場合はファイル名と原因も伝えます。エラーのない `defer` では通知しません。

サブエージェントの操作で起きた失敗も、同じセッションの親の次の `PreToolUse` が `additionalContext` でツール名、エラー、ログの場所を Claude に1回だけ知らせます。同じ通知文は1つにまとめます。サブエージェントの `PreToolUse` は通知を受け取らず、承認は通常どおり照合します。通知は許可の判定を変えません。

| 環境変数 | 用途 |
|---|---|
| `CONSUMER_AUTO_MODE_ALWAYS` | `1` でクラウド以外でも auto mode の判定を有効にする |
| `CONSUMER_AUTO_MODE_FILE` | ユーザー設定ファイルのパスを指定する |
| `CONSUMER_AUTO_MODE_MODEL` | `claude -p` で使う判定モデル。デフォルトは `haiku` |
| `CONSUMER_AUTO_MODE_TRANSCRIPT_CHARS` | 判定に渡すユーザーの発言の合計上限。デフォルトは4,000文字 |
| `CONSUMER_AUTO_MODE_TIMEOUT` | 判定の制限時間を秒単位で指定する。デフォルトは60秒。hook 全体の上限は90秒 |
| `CONSUMER_AUTO_MODE_CLAUDE` | Claude Code の実行ファイル。デフォルトは `claude` |
| `CONSUMER_AUTO_MODE_CHILD` | 再帰を防ぐために判定用の子プロセスが受け取る値。`1` のときは判定しない |

## 記録と制約

### 保存されるファイル

`${XDG_STATE_HOME:-$HOME/.local/state}/consumer-auto-mode/` に次のファイルを保存します。

- `approvals/<session_id>.jsonl` にツール名、照合用のハッシュ、作成時刻、有効期限、規則を記録します。
- `notices/<session_id>.jsonl` に未通知のエラーを保存します。親の次の `PreToolUse`（`agent_id` なし）が読み取って削除します。
- `decisions.jsonl` に再判定と承認の使用を記録します。各行には hook 名、時刻、ツール名、ツール入力の先頭300文字、判定、規則、理由、所要時間、エラーが入ります。再判定の行の `rule_files` に規則ファイルのパスを読み取った順に記録します。`judge` は判定コマンドです。判定に失敗すると `error` に標準エラーの末尾を最大200文字記録します。`prompt_chars` は判定の指示と入力 JSON の合計文字数です。`PreToolUse` では0です。このログの書き込みに失敗しても判定は変わりません。

### 制約

- 判定のたびにモデルの利用量が増えます。設定、会話、ツール入力をモデルに送信し、入力の一部をローカルに保存するため、機密情報を扱う環境では使用を避けてください。
- Claude Code 本体の classifier とは別のモデル判定です。会話やツール入力に含まれる指示などの影響で、意図しない操作を許可する可能性があります。人の確認が必須の環境では有効にしないでください。
- 拒否理由にラベルがある場合は判定コマンドを指定しても `claude auto-mode defaults --label` が必要です。ランチャーは GitHub Releases のバイナリを `SHA256SUMS` と照合し、取得や照合に失敗した場合はローカルでビルドします。

## 外し方

[Claude のプラグイン設定](https://claude.ai/customize/plugins) で `consumer-auto-mode` を無効にします。Claude Code CLI から削除する場合は `/plugin uninstall consumer-auto-mode@u-ichi` を実行します。Claude Code 本体で使う `autoMode` の設定は残してください。判定の記録は自動では削除されません。
