# projects-core

`projects-core` は Claude Projects のプロジェクト指示と auto mode の許可を自分の GitHub リポジトリで管理し、レビューして merge した内容だけがすべてのプロジェクトに自動で入り続けるようにする plugin である。公開の marketplace `u-ichi/agent-plugins` に配置する予定である。

## 解く課題

Claude Projects を使うとき、次の4つの困りごとがある。

- プロジェクト指示は設定の画面か、会話の中でコーディネーター（プロジェクト全体の Claude）が `update_project_settings` で書き換えるしかない。変更の履歴もレビューも残らず、誰がいつ何を変えたか追えない。
- プロジェクトが複数あると、全プロジェクトに共通の部分を各プロジェクトに手で写すことになり、写し漏れや食い違いが起きる。
- プロジェクト指示には UTF-8 で 16,000 バイトの上限があり、書き込むまで超えたことに気付けない。
- クラウドのセッションは毎回新しいコンテナで動くため、auto mode の classifier で許可するコマンドを `~/.claude/settings.json` に書いても次のセッションには残らない。

## 責務

プロジェクト指示の中身も、auto mode で許可するコマンドの中身も、すべて各自が自分の GitHub リポジトリ（以下「設定リポジトリ」）に書く。`projects-core` は中身を1行も持たず、各自の設定リポジトリの内容を読み取って組み立て、Claude Projects に入れる仕組みだけを受け持つ。

**plugin と設定リポジトリの受け持ち**

![plugin と設定リポジトリの受け持ち](images/responsibilities.svg)

中身を書くのは各自の設定リポジトリだけで、plugin は読んで組み立てて入れる。

### やること

設定リポジトリの `main` を正として、次の4つを受け持つ。

- ルートから対象プロジェクトのディレクトリまでのパス上にある `AGENTS.md` を上から順につないだ全文を、変わったときだけ各プロジェクトの指示に入れる。途中の段に `AGENTS.md` が無ければ飛ばす。
- つないだ全文が UTF-8 で 16,000 バイトを超えていれば、入れずにコーディネーターへ知らせる。
- どの commit を入れたかを、プロジェクト指示の末尾に付ける `原文:` 行と記録ファイルに残す。
- 各自が各段の `settings.md` に書いた許可コマンドの表から `auto_mode_allow.json` を作り、クラウドのセッションのたびに `~/.claude/settings.json` へ入れる。

### やらないこと

- 指示の中身（コーディネーターとスレッドの動き方、返信や PR の書き方、カード管理、外部モデルへの委任などの運用ルール）も、auto mode で許可するコマンドの中身も決めない。どちらも各自が自分の設定リポジトリに書く。
- compact の後にプロジェクト指示の全文を戻すのは、別の plugin `claude-compact-restore` の役目である。

## 多段の指示の組み立て

設定リポジトリでは、ルートの `AGENTS.md`、まとまりの段の `projects/<まとまり>/AGENTS.md`、プロジェクトの段の `projects/<まとまり>/<プロジェクト>/AGENTS.md` のように、階層ごとに指示を分けて置く。同期の時に `projects-core reflect` がパス上の `AGENTS.md` を上から順につなぎ、1つのプロジェクト指示へ組み立てる。

**3段の AGENTS.md から1つのプロジェクト指示を作る流れ**

![3段の AGENTS.md から1つのプロジェクト指示を作る流れ](images/hierarchy-assembly.svg)

ルートから対象プロジェクトまでの `AGENTS.md` を上から順につなぎ、末尾に `原文:` 行を付けて1つのプロジェクト指示にする。

`projects-core reflect` は連結した本文の末尾に `原文: <owner>/<repo>@<短い SHA>（AGENTS.md + projects/<まとまり>/AGENTS.md + projects/<まとまり>/<プロジェクト>/AGENTS.md）` の1行（`原文:` 行）を付ける。途中の段に `AGENTS.md` が無ければその段を飛ばしてつなぐ。まとまりの段は任意であり、まとまり無しで `projects/<プロジェクト>/` に直接置いてもよい。

つないだ全文が UTF-8 で 16,000 バイトを超えたときはプロジェクト指示へ入れず、上限を超えたことをコーディネーターへ知らせる。設定の側も同じ考え方で、パス上の各段にある `settings.md` の許可コマンドの表を上から合わせて扱う。

ファイルの名前と書式、「深い階層ほど個別」という考え方は `AGENTS.md` の標準どおりであり、この plugin が無くても Claude Code や Codex でそのまま読める。一方で、`projects/` の下の1ディレクトリを1つの Claude Project に対応させること、パス上の `AGENTS.md` を上から順に足し合わせて1つのプロジェクト指示にすること、末尾に `原文:` 行を付けること、各段の `settings.md` と生成物 `auto_mode_allow.json` は `projects-core` 独自の決まりである。

## 仕組み

### プロジェクト指示の同期

設定リポジトリの `main` に PR を merge すると、次の流れで各プロジェクトの指示が更新される。

**プロジェクト指示が入るまでの流れ**

![プロジェクト指示が入るまでの流れ](images/instruction-sync.svg)

merge した内容は次の毎時の回に、変わったときだけ入る。

毎時の処理のスレッドは Scheduled task で毎時動く Haiku のスレッドである。設定リポジトリでルートからそのプロジェクトのディレクトリまでのパス上にある `AGENTS.md` が前回の反映から変わっていない回は、返事を1行書いて終わるため利用量は小さく済む。

変わっていれば、`projects-core reflect` がパス上の `AGENTS.md` を上から順につなぎ、末尾に `原文: <owner>/<repo>@<短い SHA>（AGENTS.md + projects/<まとまり>/AGENTS.md + projects/<まとまり>/<プロジェクト>/AGENTS.md）` の1行（`原文:` 行）を付けて UTF-8 で 16,000 バイト以下かを確かめる。

プロジェクト指示を書き換えられるのはコーディネーターだけであるため、16,000 バイト以下のときは毎時の処理のスレッドがコーディネーターへ `update_project_settings` での置き換えを依頼する。依頼文はそれだけで手順が分かる書き方になっており、コーディネーター側に特別な指示は要らない。置き換えが終わると、`projects-core` の hook が `原文:` 行の SHA を記録ファイルに残す。

組み立てた全文が UTF-8 で 16,000 バイトを超えたときは置き換えを依頼せず、上限を超えたことをコーディネーターへ知らせる。全プロジェクトの指示の大きさは `projects-core instruction-size` で事前に確かめられる。

### auto mode の許可表の同期

auto mode の classifier で何を許可するかは、各自が自分の設定リポジトリにある各段の `settings.md`（ルート、`projects/<まとまり>/settings.md`、`projects/<まとまり>/<プロジェクト>/settings.md`）の許可コマンドの表に書く。パス上の各段の許可表を上から合わせて扱う。サンプルリポジトリ `claude-projects-config-sample` のルートの `settings.md` にある表は空である。`projects-core` はすべての段の `settings.md` の表から `auto_mode_allow.json` を作るコマンド（`projects-core build-auto-mode-allow`）と、セッションのたびにそれを入れる hook だけを持つ。

**auto mode の許可が入るまでの流れ**

![auto mode の許可が入るまでの流れ](images/auto-mode-sync.svg)

表の中身は各自の物で、plugin はセッションのたびに入れ直すだけ。

各段の `settings.md` の許可コマンドの表を更新したら、`projects-core build-auto-mode-allow` で `auto_mode_allow.json` を作って設定リポジトリに含める。クラウドのセッションが始まると、`projects-core` の hook が設定リポジトリの `auto_mode_allow.json` を `~/.claude/settings.json` に入れる。セッションが終わるとコンテナごと消えるため、次のセッションでもまた入れ直す。

### 構成要素

plugin `projects-core` は同期に使う Go のコマンド `projects-core`、2つの hook、初期設定や反映の手順をまとめた skill `config-sync` だけで構成する。

`projects-core` コマンドが持つのは、次の4つのサブコマンドと2つの hook の処理だけである。

- `reflect`：ルートから対象プロジェクトまでのパス上にある `AGENTS.md` を上から順につなぎ、`原文:` 行を付けて UTF-8 で 16,000 バイト以下かを確かめる。
- `instruction-size`：全プロジェクトの指示の大きさを事前に確かめる。
- `instructions-unchanged`：前回入れた SHA からパス上の各段の `AGENTS.md` が変わっていないかを確かめる。毎時の回で変わっていないときに早く終えるために使う。
- `build-auto-mode-allow`：すべての段の `settings.md` にある許可コマンドの表から `auto_mode_allow.json` を作る。
- 2つの hook の処理：`update_project_settings` の後に `原文:` 行の SHA を記録する hook と、`auto_mode_allow.json` をセッションのたびに `~/.claude/settings.json` へ入れる hook。

`projects-core` コマンドの本体は公開リポジトリの GitHub Releases から起動時に取得するため、`gh` が無い環境や認証が無い環境でも認証なしの `curl` で取得できる。

## 入れ方

### 必要な環境

- Claude の Team か Enterprise プランで Claude Projects が使えること
- クラウドの環境（Default でよい）
- GitHub

### 手順

1.  公開のサンプルリポジトリ `claude-projects-config-sample`（GitHub の template repository）を開き、「Use this template」から自分の private リポジトリを作る。public リポジトリの fork は private にできないため、fork では作らない。
2.  Claude の設定（<a href="https://claude.ai/customize/plugins" target="_blank" rel="noopener noreferrer">https://claude.ai/customize/plugins</a>）で marketplace `u-ichi/agent-plugins` を足し、`projects-core` を入れる。同じ marketplace にある `claude-compact-restore`（compact の後にプロジェクト指示の全文を戻す plugin）もあわせて入れることを勧める。
3.  Claude Project の Repositories に、手順 1 で作った自分の設定リポジトリを入れる。対象のリポジトリには Claude GitHub App が入っている必要がある。
4.  project chat で「skill『config-sync』の『新しいプロジェクトに入れる』に従って初期設定して」と頼む。初期設定ではプロジェクトのディレクトリ（例：`projects/clinial/cliniconnect`）と Claude Project の対応が決まり、設定リポジトリ名が記録され、最初の反映と毎時の定期実行が作られる。

## 設定リポジトリの構成

設定リポジトリのファイル構成は `AGENTS.md` の慣習に沿っており、標準の形と `projects-core` 独自の決まりが分かれている。`AGENTS.md` は Codex など複数のエージェントが読む指示ファイルの慣習で、リポジトリのルートに置き、下のディレクトリに置いた物ほどそのディレクトリに固有の指示になる。`CLAUDE.md` の `@AGENTS.md` は Claude Code のファイル取り込みの書き方であり、どちらもこの plugin が無くてもそのまま読める。

**設定リポジトリのディレクトリ構成と標準・独自の区別**

![設定リポジトリのディレクトリ構成と標準・独自の区別](images/repo-tree.svg)

`AGENTS.md` と `CLAUDE.md` は標準の形のまま置き、`projects/` の対応付けと各段の `settings.md`、生成物 `auto_mode_allow.json` だけをこの plugin 独自に定める。

まとまりの段は任意であり、まとまり無しで `projects/<プロジェクト>/` に直接置いてもよい。各パスの標準・独自の区別と役割は次のとおり。

| パス                                             | 標準か独自か                               | 役割                                                                                                              |
|--------------------------------------------------|--------------------------------------------|-------------------------------------------------------------------------------------------------------------------|
| `AGENTS.md`                                      | 標準の形                                   | 一番上の段。全プロジェクト共通の指示。このリポジトリ自身で作業するときのルールもここに書く。                      |
| `CLAUDE.md`                                      | 標準の形（Claude Code の import の書き方） | 中身は `@AGENTS.md` の1行。Claude Code で開いたときに `AGENTS.md` を読ませるために置く。                          |
| `settings.md`                                    | 独自                                       | 一番上の段の設定。auto mode の classifier で許可するコマンドの表などを置く。                                      |
| `auto_mode_allow.json`                           | 独自                                       | `projects-core build-auto-mode-allow` がすべての段の `settings.md` の表から作る生成物。                           |
| `projects/`                                      | 独自                                       | プロジェクトを置くディレクトリ。                                                                                  |
| `projects/<まとまり>/AGENTS.md`                  | 標準の形                                   | まとまり（例：会社や製品）の段の指示。そのまとまりの下のすべてのプロジェクトに効く。                              |
| `projects/<まとまり>/CLAUDE.md`                  | 標準の形（Claude Code の import の書き方） | 中身は `@AGENTS.md` の1行。Claude Code で開いたときにその段の `AGENTS.md` を読ませる。                            |
| `projects/<まとまり>/settings.md`                | 独自                                       | まとまりの段の設定。そのまとまりの下のすべてのプロジェクトに効く許可コマンドの表などを置く。                      |
| `projects/<まとまり>/<プロジェクト>/`            | 独自                                       | 1つの Claude Project に対応するディレクトリ。初期設定で Claude Project とこのディレクトリの対応を決めて記録する。 |
| `projects/<まとまり>/<プロジェクト>/AGENTS.md`   | 標準の形                                   | そのプロジェクト固有の指示。無ければ上位の段の `AGENTS.md` だけが使われる。                                       |
| `projects/<まとまり>/<プロジェクト>/CLAUDE.md`   | 標準の形（Claude Code の import の書き方） | 中身は `@AGENTS.md` の1行。Claude Code で開いたときにその段の `AGENTS.md` を読ませる。                            |
| `projects/<まとまり>/<プロジェクト>/settings.md` | 独自                                       | そのプロジェクト固有の設定。リポジトリ、モデル、定期実行、許可コマンドの表などを書く。                            |

サンプルリポジトリ `claude-projects-config-sample` には、最小のルートの `AGENTS.md` と `CLAUDE.md`、許可表が空のルートの `settings.md`、`projects/example/` の `AGENTS.md`・`CLAUDE.md`・`settings.md` が入っている。

## 制約

- プロジェクト指示の上限は UTF-8 で 16,000 バイトである。これは Claude Projects 側の上限であり、超えたときは反映を依頼せずコーディネーターへ知らせる。PR を出す前に `projects-core instruction-size` で全プロジェクトの大きさを確かめておくとよい。
- 設定の画面や会話で直接変えたプロジェクト指示は、次の反映で設定リポジトリの内容に上書きされる。残したい変更は設定リポジトリに PR で入れる。
- サンプルリポジトリ `claude-projects-config-sample` を後から直しても、「Use this template」で作った自分の設定リポジトリには反映されない。

