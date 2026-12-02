---
name: config-sync
description: projects-core で新しい Claude Project を初期設定するとき、毎時の定期実行で設定リポジトリの main をプロジェクト指示に反映するとき、projects-core の利用をやめて元の指示に戻すとき、設定リポジトリの AGENTS.md や settings.md を変える PR を出すときに呼ぶ。
---

# config-sync

コマンドの実体は plugin の `tools/projects-core` である。`Skill` ツールの出力先頭に `Base directory for this skill: <dir>` があるときは `<dir>/../../tools/projects-core` を呼べる。インストール先を探して呼ぶときは次のコマンドを使う（以下、本文ではコマンドを `projects-core` と書く）。

```sh
"$(sh -c 'ls -td ~/.claude/plugins/synced/*/projects-core*/tools ~/.claude/plugins/cache/*/projects-core*/*/tools ~/.claude/plugins/*/*/projects-core*/tools ~/.claude/plugins/marketplaces/*/plugins/projects-core/tools 2>/dev/null | head -1')/projects-core"
```

使い方は次のとおりである。

```text
usage: projects-core {init --repo <owner>/<name> --project <directory> [--current <file>] | init --remove | reflect | instructions-unchanged [ref] | instruction-size [--repo <owner>/<name>] | build-auto-mode-allow [--repo <owner>/<name>] [--check] | hook {config-sync|auto-mode}}
```

- 状態は共有フォルダ `/mnt/project-files/projects-core/` に置かれ（環境変数 `PROJECTS_CORE_DIR` で変えられる）、プロジェクトごとに別の場所になる。そのため `init` と `reflect` は必ず対象プロジェクトの中のセッションで実行する。
- プロジェクト指示を書き換える `update_project_settings` を呼べるのはコーディネーター（project chat の Claude、プロジェクト全体の Claude）だけである。スレッドは自分で書き換えず、コーディネーターに依頼する。

## 新しいプロジェクトに入れる

コーディネーターが行う。

- 前提として、Claude Project の Repositories に設定リポジトリ `<owner>/<name>` が入っていて、設定リポジトリの `main` に `<directory>/AGENTS.md`（例: `projects/example/AGENTS.md`、`projects/<まとまり>/<プロジェクト>/AGENTS.md`）があることを確認する。`init` はこのファイルが `main` に無いと失敗する。
- 置き換え前のプロジェクト指示の中身が設定リポジトリに無いときは、置き換えると消える。残したい中身があるときは、先に設定リポジトリの `AGENTS.md` に PR で入れて `main` に merge してから手順 3 以降を行う。
- `init` は実行のたびに設定リポジトリの `origin` から `main` を取得してから `<directory>/AGENTS.md` を確かめる。そのため PR を merge した直後に続けて `init` してよい。

1. 利用者にプロジェクトのディレクトリ `<directory>` を確認する。`<directory>` は `projects/` で始まる設定リポジトリ内のディレクトリ（例: `projects/example`、`projects/<まとまり>/<プロジェクト>`）である。`projects/` で始まらないと `init` は使い方の行を出して終了コード 2 で止まる。
2. 今のプロジェクト指示が空でなければ、その全文をそのままファイルに書き出す（例: `/tmp/current-instructions.md`）。
3. `projects-core init --repo <owner>/<name> --project <directory> --current <file>` を実行する（今のプロジェクト指示が空なら `--current` は付けない）。
   - `--current` で渡した全文は `current.md` に残る。設定されていない状態（`init --remove` の後や最初）から `init` したときは、`--current` で渡した全文を `before-init.md` に書き（前からあれば書き換える）、`--current` を付けなかったとき（今の指示が空のとき）は空の `before-init.md` を書く。すでに設定されているプロジェクトでもう一度 `init` したとき（ディレクトリを直すときなど）は `before-init.md` を変えない。hook による置き換えと `init --remove` でも `before-init.md` は変わらず消えない。つまり `before-init.md` には `projects-core` に切り替える直前の指示が残る。
   - `--current` のファイルが空・無い・UTF-8 でないときは失敗し、何も書かれない。
   - `init` を実行すると前の依頼の記録（`requested`、`applied-sha`）が消え、`--current` を付けなければ `current.md` も消えるので、ディレクトリを直すためにもう一度 `init` したときや、切り戻した後にもう一度 `init` したときも、次の `reflect` で置き換えの依頼が出る。
4. `projects-core reflect` を実行する。1行目は結果である。1行目が `反映 <sha>（依頼した）` のときだけ、コーディネーター自身が2行目以降の依頼文（`next.md` を `Read` して全文を `instructions` に入れ、`update_project_settings` を呼ぶ手順）どおりに置き換える。置き換えると hook `config-sync` が `原文:` 行の SHA を記録する。1行目が `反映 <sha> 上限超え` のときは置き換えず、2行目以降の知らせ（UTF-8 で 16,000 バイトを超えたので反映しておらず、設定リポジトリで削る PR を出す旨）を利用者に伝える。
5. 毎時の定期実行（Scheduled task）を作る。プロンプトは「skill『config-sync』の『毎時の反映』に従う」とする。変わっていない回は1行で終わるため、モデルは小さいモデルでよい。

## 毎時の反映

毎時の定期実行（Scheduled task）のスレッドが行う。

1. `projects-core reflect` を1回実行する。
2. 1行目をそのままこの回の結果として返す。1行目は次のいずれかである。
   - `反映 未設定`（`init` していない。何もしない）
   - `反映 変わりなし <sha>`
   - `反映 <sha>（依頼した）`
   - `反映 <sha> 依頼済み`（3時間以内に依頼済み。何もしない）
   - `反映 <sha> 上限超え`
   - `失敗: …`
3. 2行目以降があれば、その文を変えずにそのままコーディネーターに送る（`反映 <sha>（依頼した）` のときは置き換えの依頼、`反映 <sha> 上限超え` のときは UTF-8 で 16,000 バイトの上限を超えたため反映しておらず設定リポジトリで削る PR を出す旨の知らせ）。依頼文の再送は `reflect` が決めるため、スレッドは自分で再送しない。`反映 <sha>（依頼した）` の後、3時間たっても置き換えを確認できなければ `reflect` が依頼文を1回だけ出し直し、その再送からさらに3時間たっても確認できなければ `失敗:` を返す。最初の依頼から6時間以上たってから次の `reflect` が動いたときは、再送せずに `失敗:` を返す。
4. 1行目が `失敗:` で始まるときは、その行を利用者に見える形で報告する。

- 置き換えの可否は判定しない。`main` に merge された内容はレビュー済みとして扱う。

## 切り戻し

コーディネーターが行う。

1. `projects-core init --remove` を実行する。設定リポジトリとの対応が消え、以後の `reflect` は `反映 未設定` になる。`previous.md` があれば `前の版: <path>`、`before-init.md` があれば空でも `切り替え前: <path>` を出力する（どちらのファイルも消さない）。
2. 戻したい版のファイル（直前の版に戻すなら `前の版:` のパス、`projects-core` に切り替える前の指示に戻すなら `切り替え前:` のパス）を `Read` し、その全文を `instructions` に入れて `update_project_settings` を呼ぶ。`切り替え前:` のファイルが空なら、`instructions` を空文字にして `update_project_settings` を呼ぶ（切り替える前の指示が空だったため）。
3. 毎時の定期実行（Scheduled task）を止める。

- `previous.md` は置き換えのたびに直前の全文で上書きされる。`projects-core` に切り替える直前の指示は `before-init.md` にだけ残る。

## 設定リポジトリを変える PR

設定リポジトリに PR を出すスレッドが行う。

- 指示（各段の `AGENTS.md`）を変える PR を出す前に、設定リポジトリの clone のルートで `projects-core instruction-size`（`origin` から `<owner>/<name>` を取れない環境では `--repo <owner>/<name>` を付ける）を実行し、全プロジェクトが UTF-8 で 16,000 バイト以下であることを確かめる。
- 各段の `settings.md` の `## auto mode の classifier で許可するコマンド` の表を変えたら、リポジトリのルートで `projects-core build-auto-mode-allow`（`origin` から `<owner>/<name>` を取れない環境では `--repo <owner>/<name>` を付ける）を実行して `auto_mode_allow.json` を作り直し、同じ PR に入れる（`--check` を付けると一致だけを確かめられる）。
- 表は3列（見出し行、区切り行、各行）で書く。2列目が分類（rule）、3列目が classifier にそのまま渡る英文である。見出し行、区切り行、各行のどれも行の先頭を `|` で始める（先頭が `|` でない行は表の行として読まれず、許可に入らない）。セルに `|` を書かない（`\|` も不可）。空のセルを作らない。`auto_mode_allow.json` の各項目は `Pre-authorized by the user <owner> for <対象> (<2列目>, reviewed in <owner>/<name> <path>): <3列目>` の形で作られ、先頭に `$defaults` が入る。
- hook `auto-mode` がクラウドのセッションのたびに設定リポジトリの `auto_mode_allow.json` を `~/.claude/settings.json` に入れる。
