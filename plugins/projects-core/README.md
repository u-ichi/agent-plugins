# projects-core

ローカルの Claude Code では、リポジトリごとに作業の会話を分けて開き、リポジトリに置いた指示（`AGENTS.md`・`CLAUDE.md`）と skill・hook をそのまま使える。Claude Projects ではプロジェクト全体の会話（コーディネーター）と作業ごとの会話（スレッド）に分かれており、プロジェクト指示は設定画面かコーディネーターで書き換え、skill・hook は plugin にして claude.ai に入れる必要がある。

`projects-core` は、自分の GitHub リポジトリ1つ（以下、設定リポジトリ）に置いた指示と plugin（skill・hook・output style）を、Claude Projects の全プロジェクトとそのコーディネーター・スレッドに自動で適用し続ける plugin である。

この README で使う言葉は次のとおり。

| 言葉 | 指すもの |
|---|---|
| Claude Projects | 製品の名前。 |
| プロジェクト | Claude Projects で作る1つのプロジェクト。 |
| プロジェクト指示 | プロジェクトの設定にある指示。そのプロジェクトのすべての会話の先頭に入る。 |
| スレッド | プロジェクトの中で作業ごとに立つ会話。クラウドの環境にリポジトリの clone を持ち、調査・実装・テスト・PR 作成を進める。 |
| コーディネーター | プロジェクト全体の会話（project chat）を受け持つ Claude。プロジェクト指示の書き換えとスレッドの作成・連絡を受け持ち、リポジトリの clone は持たない。 |
| 設定リポジトリ | 自分の指示と plugin を置く private の GitHub リポジトリ。ひな形リポジトリから作る。 |
| 反映 | 設定リポジトリの `main` にある `AGENTS.md` をつないで、プロジェクト指示に書き込むこと。 |
| `原文:` 行 | 反映したプロジェクト指示の末尾に付く1行。元にした commit の SHA とファイルを示す。 |

## Claude Code から Claude Projects に移行すると困ること

ローカルの Claude Code で使っていた指示・skill・hook と作業の進め方を Claude Projects にそのまま持ち込もうとすると、次のことで困る。

- ローカルでは作業ごとにリポジトリの clone で会話を分けて進められるが、Claude Projects では project chat（コーディネーター）にリポジトリの clone が無く、逆にスレッドからはプロジェクト指示の書き換えやプロジェクト全体の調整ができない。役割を分けないと、project chat で実物を見ずに推測で答えたり1つの会話に複数の作業が混ざったりし、スレッド側もどこまで自分で決めて進めるかが定まらず確認が増える。
- ローカルではリポジトリに置いた skill・hook がそのまま動くが、Claude Projects では plugin にまとめて claude.ai に marketplace から入れないと使えない。
- ローカルでは共通の指示を `~/.claude/CLAUDE.md` やリポジトリの `CLAUDE.md` に1回書けば済むが、Claude Projects ではプロジェクトごとにプロジェクト指示を設定画面で貼り直すことになり、漏れや食い違いが出る。変更の履歴も残らない。
- プロジェクト指示には上限（16,000 文字）があり、超えているかは書き込むまで分からない。
- 会話の途中で設定リポジトリの指示や skill を変えても、動いているコーディネーターやスレッドには変更が届かない。
- ローカルでは compact の後に `CLAUDE.md` が読み直されるが、Claude Projects のプロジェクト指示は読み直されず、読んだ skill の中身とともに要約に置き換わり、書き方などのルールが落ちる。
- Claude Projects では返信を終えて次の入力を待つ間に Claude Code のプロセスが終了し、次の入力で再開する。プロセスの再開をはさんだ compact では、Claude Code の不具合で Skill ツールで呼んだ skill の中身が付け直されないことがあり、ローカルよりこの不具合に当たりやすい。

**入れる前のプロジェクト指示の書き換え**

![入れる前のプロジェクト指示の書き換え](images/problem-before.svg)

プロジェクトごとに設定画面で直接書くかコーディネーターに頼むしかなく、①変更の履歴が残らない、②共通部分の写し漏れと食い違い、③書き込むまで気付けない 16,000 文字の上限が起きる。

**入れた後のプロジェクト指示の反映**

![入れた後のプロジェクト指示の反映](images/solution-after.svg)

設定リポジトリの `main` にある `AGENTS.md` を `projects-core` が毎時つないで上限を確かめ、変わったプロジェクトのコーディネーターへ書き換えを頼む。各プロジェクトのプロジェクト指示は `main` の同じ commit の内容にそろう。

## コーディネーターとスレッドの役割分担

Claude Projects で品質を保ちながら手戻りと確認を減らすため、会話の仕組みに合わせてコーディネーターとスレッドの役割を分ける。

- **コーディネーター（project chat）**：プロジェクト全体の窓口と調整を受け持つ。
  - チャットでの質問には既存の記録やスレッドの返信を読んでその場で答え、コードや設定を変える作業・リポジトリを読む調査は目的ごとに1本のスレッドへ渡す（別目的の作業は同じファイルを触る場合も順番待ちにせず並行して進め、後から merge する側が `main` に追従する）。
  - スレッドを立てる前に解決済みを含む既存スレッドを確認し、同じ目的のスレッドがあれば新しく立てずにそこへ連絡する。題名と状態記号は立てた後は各スレッド自身が更新するため、外から書き換えない。
  - 毎時の定期実行から届いた `main` のプロジェクト指示の置き換え依頼を `update_project_settings` で適用し、スレッドから届いた完了や相談の返信がゴールと上がる範囲に沿っているかを確認する。
- **スレッド（作業ごとの会話）**：1つの目的のゴール達成まで責任を持つ。
  - クラウドの環境にあるリポジトリの実物と実行結果を確認してから判断・報告し、目的や前提の変更・トレードオフ・戻せない操作や外部に出る操作・出来上がりのレビューの4つだけを利用者に上げ、実装の細部は自分で決めて PR などに記録する。
  - 利用者は途中の経過や内部の連絡を追わない前提で、1通ごとに何の作業で何が分かり何を頼むかが単独で分かる返信を書き、ターンを終えるときに次に動く人に合わせて自分の題名の状態記号をそろえる。

特定の環境に依存しない最小の役割分担（共通指示の節と skill `coordinator-rules`・`thread-rules`）は、公開のひな形リポジトリ [`u-ichi/projects-core-config-template`](https://github.com/u-ichi/projects-core-config-template) に入れてある。利用者は自分の設定リポジトリで開発体制に合わせて書き換え、`projects-core` がプロジェクト指示の反映と会話途中・compact 後の入れ直しによってコーディネーターとスレッドの両方を今の `main` のルールに保つ。

## 適用の3つの経路

設定リポジトリの `main` の内容は、次の3つの経路でコーディネーターとスレッドまで届く。

**設定リポジトリの main からスレッドまでの3つの経路**

![設定リポジトリの main からスレッドまでの3つの経路](images/update-delivery.svg)

1. `AGENTS.md`：毎時の定期実行がルート・プロジェクトグループ・プロジェクトの `AGENTS.md` を順につなぎ、変わったときだけプロジェクト指示に反映する。初期設定（skill `config-sync`）をしたプロジェクトだけで動く。
2. `plugins/` の skill・hook・output style：設定リポジトリを claude.ai に marketplace として足すと、`main` が変わるたびに claude.ai が plugin の新しいバージョンを作り、全プロジェクトの次に始まる会話から使える。この経路は claude.ai の marketplace の仕組みであり、`projects-core` のコードは関わらない。
3. 会話の途中の変更と compact：`projects-core` の hook は会話中や compact の後に最新のプロジェクト指示と直前の区間で読んだ Markdown を会話に戻す。Skill ツールで呼び直せる skill は全文の代わりに呼び直しを案内する。初期設定をしていないプロジェクトでも動く。

## 入れ方

### 必要な環境

- Claude Projects が使える Claude のアカウント（個人プランでも使える）
- クラウドの環境（Default でよい）。hook と反映のコマンドはどれも Go のバイナリ `projects-core` で動き、`python3` は要らない。バイナリは初回に GitHub Releases から取得する
- GitHub

### 手順

1.  公開のひな形リポジトリ [`u-ichi/projects-core-config-template`](https://github.com/u-ichi/projects-core-config-template)（GitHub の template repository）を開き、「Use this template」から自分の private リポジトリを作る。これが設定リポジトリになる。public リポジトリの fork は private にできないため、fork では作らない。
2.  Claude の設定（<a href="https://claude.ai/customize/plugins" target="_blank" rel="noopener noreferrer">https://claude.ai/customize/plugins</a>）で marketplace `u-ichi/agent-plugins` を足し、`projects-core` を入れる。
3.  同じ <a href="https://claude.ai/customize/plugins" target="_blank" rel="noopener noreferrer">https://claude.ai/customize/plugins</a> で、手順 1 で作った設定リポジトリを marketplace として足し、自分の plugin を入れる。
4.  プロジェクトの Repositories に、手順 1 で作った設定リポジトリを入れる。対象のリポジトリには Claude GitHub App が入っている必要がある。
5.  project chat で「skill『config-sync』の『新しいプロジェクトに入れる』に従って初期設定して」と頼む。初期設定では、設定リポジトリのどのディレクトリ（例：`projects/example` や `projects/acme/web`）がこのプロジェクトに当たるかが決まり、設定リポジトリ名が記録され、最初の反映と毎時の定期実行が作られる。

手順 2 の後は、手順 5 の初期設定の前でも、経路3の hook がすべての会話で動く。

## 設定リポジトリに指示と plugin を置く

指示と役割分担の本文は各自の設定リポジトリに置き、ひな形リポジトリから始めてプロジェクトに合わせて育てる。`projects-core` は設定リポジトリの内容を読んで組み立て、プロジェクト指示と会話に入れ続ける仕組みを受け持つ。

**plugin と設定リポジトリの受け持ち**

![plugin と設定リポジトリの受け持ち](images/responsibilities.svg)

設定リポジトリ1つに、指示と設定（`AGENTS.md`・`settings.md`）と、自分の plugin（`.claude-plugin/marketplace.json`・`plugins/<plugin>/`）を並べて置く。

**設定リポジトリ1つから指示と plugin が届く2つの経路**

![設定リポジトリ1つから指示と plugin が届く2つの経路](images/config-delivery-paths.svg)

プロジェクト指示は毎時の定期実行で、skill・hook・output style は claude.ai の marketplace の更新で全プロジェクトに届く。

**plugin の中身とスレッドでの動き**

![plugin の中身とスレッドでの動き](images/plugin-contents.svg)

`skills/<名前>/SKILL.md`、`hooks/hooks.json`、`output-styles/<名前>.md`、`tools/` を1つの plugin に並べて置くと、それぞれ異なる仕組みでスレッドに効く。

- **plugin の名前の決め方**：claude.ai から届いた plugin は、スレッドの環境の `~/.claude/plugins/synced/` の下に plugin の名前のフォルダで置かれ、skill や hook は `ls -td ~/.claude/plugins/synced/*/<plugin>*/...` のように名前で自分のフォルダを探す。そのため、名前は有効にしているすべての marketplace の plugin の中で重ならず、ほかの plugin の名前の先頭部分にもならないようにする。`plugin` や `skill` のような種類の語や汎用の語は使わず、何をするかを表す名前にする。
- **plugin の新しいバージョンのフォルダ**：plugin の新しいバージョンが届くと、フォルダ名は `manifest.json` の `generation`（何回目のバージョンか）に合わせて `<plugin>`（`generation` が無いか 1）か `<plugin>~g<generation>` になり、前のバージョンのフォルダが残ることがある。今使うフォルダは `manifest.json` の `generation` で決まる（`projects-core` の hook もこの規則で今のフォルダを選ぶ）。

**共通の仕組みと各自の設定リポジトリの境界**

![共通の仕組みと各自の設定リポジトリの境界](images/shared-vs-own-boundary.svg)

公開の `projects-core` とひな形リポジトリは、反映、16,000 文字の確認、会話への入れ直し、コーディネーターとスレッドの役割分担のひな形、およびひな形の CI の確認を受け持つ。各自の設定リポジトリは、自分の指示と自分の skill・hook・output style を受け持つ。

## ルート・プロジェクトグループ・プロジェクトの指示の組み立て

設定リポジトリでは、指示を次の3か所に分けて置ける。

- ルートの `AGENTS.md`（および `schemaVersion: 2` での `AGENTS.claude.md`）：全プロジェクト共通の指示
- プロジェクトグループの `projects/<project-group>/AGENTS.md`（および `AGENTS.claude.md`）：そのプロジェクトグループの下にある複数のプロジェクトに共通する指示
- プロジェクトのディレクトリの `projects/<project-group>/<project>/AGENTS.md`（および `AGENTS.claude.md`）：1つのプロジェクトだけの指示

設定リポジトリのルートに `projects-core.json`（`{"schemaVersion": 2}`）を置くと、各階層の `AGENTS.md` の直後に Claude Projects 専用の `AGENTS.claude.md` も連結される。`projects-core.json` が無い既存リポジトリは `schemaVersion: 1` として従来どおり `AGENTS.md` のみを連結して動作し、`projects-core reflect` がコーディネーターへ移行用の修正依頼を自動で送る（`config-migrations.json` で 7 日間重複を抑止し、`main` 側の更新で自動消去する）。今後の構成変更も `projects-core` 内の共通移行ルール一覧へ追加するだけで同じ仕組みで検出・修正依頼できる。

プロジェクトグループは、複数のプロジェクトに共通する指示と設定を置くためのディレクトリで、置くかどうかは任意である。共通にする物が無ければ、`projects/<project>/` のように `projects/` の直下にプロジェクトのディレクトリを置く。

プロジェクト指示は、ルート、プロジェクトグループ、プロジェクトの順に `AGENTS.md` を並べてつないだものである。たとえばプロジェクトグループ acme の下のプロジェクト web なら、`AGENTS.md` → `projects/acme/AGENTS.md` → `projects/acme/web/AGENTS.md` の順につなぐ。つなぐのは反映の時の `projects-core reflect` である。

**ルート・プロジェクトグループ・プロジェクトの AGENTS.md から1つのプロジェクト指示を作る流れ**

![ルート・プロジェクトグループ・プロジェクトの AGENTS.md から1つのプロジェクト指示を作る流れ](images/hierarchy-assembly.svg)

`projects-core reflect` は、つないだ本文の末尾に `原文: <owner>/<repo>@<短い SHA>（AGENTS.md + projects/<project-group>/AGENTS.md + projects/<project-group>/<project>/AGENTS.md）` の1行（`原文:` 行）を付ける。プロジェクトグループやプロジェクトのディレクトリに `AGENTS.md` が無ければ、そこを飛ばしてつなぐ。

つないだ全文が 16,000 文字を超えたときはプロジェクト指示へ入れず、上限を超えたことをコーディネーターへ知らせる。

ファイルの名前と書式、「深い階層ほど個別」という考え方は `AGENTS.md` の標準どおりであり、この plugin が無くても Claude Code や Codex でそのまま読める。一方で、`projects/` の下のディレクトリを1つのプロジェクトに当てること、プロジェクトグループを置けること、ルート、プロジェクトグループ、プロジェクトの順に `AGENTS.md` をつないで1つのプロジェクト指示にすること、末尾に `原文:` 行を付けること、`settings.md` は `projects-core` 独自の仕様である。

## 設定リポジトリの構成

設定リポジトリのファイル構成は `AGENTS.md` の慣習に沿っている。下の表では、この慣習や Claude Code の仕様どおりの物を「標準の形」、`projects-core` だけの仕様を「独自」と書く。`AGENTS.md` は Codex など複数のエージェントが読む指示ファイルの慣習で、リポジトリのルートに置き、下のディレクトリに置いた物ほどそのディレクトリに固有の指示になる。`CLAUDE.md` の `@AGENTS.md` は Claude Code のファイル取り込みの書き方であり、どちらもこの plugin が無くてもそのまま読める。

**設定リポジトリのディレクトリ構成と標準・独自の区別**

![設定リポジトリのディレクトリ構成と標準・独自の区別](images/repo-tree.svg)

`AGENTS.md`、`CLAUDE.md`、`.claude-plugin/marketplace.json`、`plugins/<plugin>/` は標準の形のまま置き、`projects/` の下の構成と `settings.md` だけをこの plugin 独自に定める。

表は、プロジェクトグループ `<project-group>` の下にプロジェクト `<project>` を置いた場合である。各パスの標準・独自の区別と役割は次のとおり。

| パス | 標準か独自か | 役割 |
|---|---|---|
| `AGENTS.md` | 標準の形 | ルートの指示。全プロジェクト共通の指示とコーディネーター・スレッドの役割を書く。このリポジトリ自身で作業するときのルールもここに書く。 |
| `CLAUDE.md` | 標準の形（Claude Code の import の書き方） | 中身は `@AGENTS.md` の1行。Claude Code で開いたときに `AGENTS.md` を読ませるために置く。 |
| `settings.md` | 独自 | ルートの設定。全プロジェクト共通の設定があれば書く。 |
| `.claude-plugin/marketplace.json` | 標準の形（Claude Code の plugin marketplace） | 設定リポジトリを marketplace として登録するための定義ファイル。自分の plugin の一覧を書く。 |
| `plugins/<plugin>/` | 標準の形（Claude Code の plugin） | 自分の plugin を置くディレクトリ。中に `skills/`、`hooks/hooks.json`、`output-styles/`、`tools/` を置く。 |
| `plugins/<plugin>/consumer-auto-mode/settings.json` | `consumer-auto-mode` 独自 | plugin [consumer-auto-mode](../consumer-auto-mode/README.md) が読む auto mode の許可規則。 |
| `projects/` | 独自 | プロジェクトグループとプロジェクトのディレクトリを置くディレクトリ。 |
| `projects/<project-group>/` | 独自 | プロジェクトグループ（任意）。その下にある複数のプロジェクトに共通する指示（`AGENTS.md`）と設定（`settings.md`）を置く。 |
| `projects/<project-group>/AGENTS.md` | 標準の形 | プロジェクトグループの指示。`projects/<project-group>/` の下のすべてのプロジェクトのプロジェクト指示に入る。 |
| `projects/<project-group>/CLAUDE.md` | 標準の形（Claude Code の import の書き方） | 中身は `@AGENTS.md` の1行。Claude Code で開いたときにこのディレクトリの `AGENTS.md` を読ませる。 |
| `projects/<project-group>/settings.md` | 独自 | プロジェクトグループの下のプロジェクトに共通する設定があれば書く。 |
| `projects/<project-group>/<project>/` | 独自 | 1つのプロジェクトに当たるディレクトリ。初期設定で、どのプロジェクトがこのディレクトリを使うかを決めて記録する。 |
| `projects/<project-group>/<project>/AGENTS.md` | 標準の形 | このプロジェクトだけの指示。無ければルートとプロジェクトグループの `AGENTS.md` だけが使われる。 |
| `projects/<project-group>/<project>/CLAUDE.md` | 標準の形（Claude Code の import の書き方） | 中身は `@AGENTS.md` の1行。Claude Code で開いたときにこのディレクトリの `AGENTS.md` を読ませる。 |
| `projects/<project-group>/<project>/settings.md` | 独自 | このプロジェクトだけの設定。リポジトリ、モデル、定期実行などを書く。 |

ひな形リポジトリ [`u-ichi/projects-core-config-template`](https://github.com/u-ichi/projects-core-config-template) には、コーディネーターとスレッドの役割分担を含むルートの `AGENTS.md` と `CLAUDE.md`、`projects/example/` の `AGENTS.md`・`CLAUDE.md`・`settings.md`、`.claude-plugin/marketplace.json`、および `coordinator-rules`・`thread-rules` などの skill・hook・output style を持つ plugin `plugins/thread-conduct/` が入っている。

## 仕組み

### プロジェクト指示の反映

設定リポジトリの `main` が変わると、次の流れで各プロジェクトのプロジェクト指示が書き換わる。

**プロジェクト指示に反映するまでの流れ**

![プロジェクト指示に反映するまでの流れ](images/instruction-sync.svg)

`main` の変更は、次の毎時の定期実行で、変わったときだけ反映する。

毎時の定期実行は、初期設定で作る Scheduled task で、毎時 Haiku のスレッドとして動く。ルート・プロジェクトグループ・プロジェクトの `AGENTS.md` が前回の反映から変わっていなければ、返事を1行書いて終わるため利用量は小さく済む。

変わっていれば、`projects-core reflect` がルート・プロジェクトグループ・プロジェクトの順に `AGENTS.md` をつなぎ、末尾に `原文:` 行を付けて 16,000 文字以下かを確かめる。

プロジェクト指示を書き換えられるのはコーディネーターだけであるため、16,000 文字以下のときは毎時の定期実行のスレッドがコーディネーターへ `update_project_settings` での書き換えを依頼する。依頼文はそれだけで手順が分かる書き方になっており、コーディネーター側に特別な指示は要らない。書き換えが終わると、`projects-core` の hook が `原文:` 行の SHA を記録し、次の毎時の定期実行はこの SHA と比べる。

組み立てた全文が 16,000 文字を超えたときは書き換えを依頼せず、上限を超えたことをコーディネーターへ知らせる。全プロジェクトの指示の文字数は `projects-core verify` で事前に確認できる。

### 会話への入れ直し

hook `projects-core hook instruction-refresh` が、コーディネーターとスレッドの会話に入っている指示を `main` の今の中身に保つ。設定は無く、初期設定をしていないプロジェクトでも動く。

- compact の後にプロジェクト指示の全文を戻す。別の hook がファイルを登録していない場合、Claude Projects では会話開始時の指示と `current.md` の `原文:` が同じリポジトリを指していれば `current.md` を使う。`init --remove` で設定を解除した後やリポジトリが一致しないときは会話に記録した指示を使う。
- `Read` や Bash で全文を読んだ plugin の Markdown は現在のバージョンから戻す。`~/.claude/plugins/.trash/` は対象外とする。`Skill` で呼び直せる skill は1行で呼び直しを案内する。2回目以降の compact では直前の区間で読まなかった Markdown の全文を省き、使うときに `Read` で読み直せるようパスをまとめて知らせる。
- 会話の途中で、プロジェクト指示の末尾の `原文:` 行の SHA が変わり本文も変わっていたら今のプロジェクト指示の全文を入れる（SHA だけの更新では入れない）。plugin の新しいバージョンが届いたら、`Skill` ツールで呼び直せる skill（frontmatter だけの変更を除く）には更新を知らせる1行を出し、それ以外の全文を読んだファイルには新しい本文を1回だけ入れる。
- プロセスの再開をはさんだ compact の後に Claude Code の不具合で付け直されない skill について、Skill ツールでの呼び直しを求める。

どの tool の呼び出しも止めず、hook の出力の `additionalContext`（Claude Code が会話に足す文）で中身を足すだけである。動きの詳細、測定と観測の結果は [スレッドへの入れ直しの hook](docs/instruction-refresh.md) にある。

### 構成要素

plugin `projects-core` は、反映と入れ直しに使う Go のコマンド `projects-core`、初期設定や反映の手順をまとめた skill `config-sync` で構成する。

`projects-core` コマンドが持つのは、次の6つのサブコマンドと2つの hook の処理である。

- `init`：プロジェクトと設定リポジトリのディレクトリの対応を初期設定・解除する（`--reflect` を付けると初期設定に続けて `reflect` も実行する）。
- `reflect`：ルート・プロジェクトグループ・プロジェクトの順に `AGENTS.md` をつなぎ、`原文:` 行を付けて 16,000 文字以下かを確認する。
- `instruction-size`：全プロジェクトの指示の文字数を事前に確認する。
- `check-config`：設定リポジトリの `projects-core.json` と移行ルール一覧を照合し、移行が必要な項目と手順を表示する。
- `verify`：`instruction-size` と `check-config --strict` をまとめて実行し、全プロジェクトの文字数上限と設定構成を一度に確認する。
- `instructions-unchanged`：設定中の指示と指定した ref（デフォルトは `origin/main`）から組み立てた指示、および未送信の設定移行依頼の有無を比較する。`変わりなし`、`変わった`、`未設定` のいずれかを1行で出力する。比較できないときは `失敗:` で始まる1行に理由を出す。
- `hook config-sync`：`update_project_settings` の後に `原文:` 行の SHA を記録する。
- `hook instruction-refresh`：会話への入れ直しを行う。

`projects-core` コマンドの本体は公開リポジトリの GitHub Releases から起動時に取得するため、`gh` が無い環境や認証が無い環境でも認証なしの `curl` で取得できる。

## 制約

- Claude Projects の設定画面はプロジェクト指示の上限を 16,000 文字と表示する。`projects-core` は UTF-16 のコード単位で文字数を数える。16,000 文字を超えたときは反映を依頼せずコーディネーターへ知らせる。`AGENTS.md` を変えたら `projects-core verify` で全プロジェクトの指示の文字数を確認しておくとよい。
- 設定の画面や会話で直接変えたプロジェクト指示は、次の反映で設定リポジトリの内容に上書きされる。残したい変更は設定リポジトリに書く。
- ひな形リポジトリ [`u-ichi/projects-core-config-template`](https://github.com/u-ichi/projects-core-config-template) を後から直しても、「Use this template」で作った設定リポジトリには反映されない。

## テスト

```sh
go -C plugins/projects-core/go test ./...
python3 -m unittest discover -s plugins/projects-core/tests
```

2つ目のコマンドは、hook を `hooks/hooks.json` の登録どおりに起動して動きを確かめる開発用のテストである（`python3` が要るのはこのテストだけ）。
