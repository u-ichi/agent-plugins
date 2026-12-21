---
name: config-sync
description: projects-core でClaude Projects の新しいプロジェクトを初期設定するとき、毎時の定期実行で設定リポジトリの main をプロジェクト指示に反映するとき、projects-core の利用をやめて元の指示に戻すとき、設定リポジトリの AGENTS.md・AGENTS.claude.md を変える PR を出すときに呼ぶ。
---

# config-sync

コマンドの実体は plugin の `tools/projects-core` である。`Skill` ツールの出力先頭に `Base directory for this skill: <dir>` があるときは `<dir>/../../tools/projects-core` を呼べる。インストール先を探して呼ぶときは次のコマンドを使う（以下、本文ではコマンドを `projects-core` と書く）。

```sh
"$(sh -c 'ls -td ~/.claude/plugins/synced/*/projects-core*/tools/projects-core ~/.claude/plugins/cache/*/projects-core*/*/tools/projects-core ~/.claude/plugins/*/*/projects-core*/tools/projects-core ~/.claude/plugins/marketplaces/*/plugins/projects-core/tools/projects-core 2>/dev/null | head -1')"
```

使い方は次のとおりである。

```text
usage: projects-core {init --repo <owner>/<name> --project <directory> [--repo-dir <dir>] [--current <file>] | init --remove | reflect [--repo-dir <dir>] | instructions-unchanged [--repo-dir <dir>] [ref] | instruction-size [--repo <owner>/<name>] | check-config [--repo <owner>/<name>] [--repo-dir <dir>] [--ref <ref>] [--json] [--strict] | hook config-sync}
```

- 状態は共有フォルダ `/mnt/project-files/projects-core/` に置かれ（環境変数 `PROJECTS_CORE_DIR` で変えられる）、プロジェクトごとに別の場所になる。そのため `init` と `reflect` は必ず対象プロジェクトの中のセッションで実行する。
- プロジェクト指示を書き換える `update_project_settings` を呼べるのはコーディネーター（project chat の Claude、プロジェクト全体の Claude）だけである。スレッドは自分で書き換えず、コーディネーターに依頼する。

## 新しいプロジェクトに入れる

そのプロジェクトの中のセッション（コーディネーターでもスレッドでもよい。設定リポジトリの `origin` から `main` を取得できる環境が必要）が行い、プロジェクト指示の置き換えだけはコーディネーターが行う。

- 前提として、プロジェクトの Repositories に設定リポジトリ `<owner>/<name>` が入っていて、設定リポジトリの `main` に `<directory>/AGENTS.md`（または `projects-core.json` で `schemaVersion: 2` を有効にしている場合は `<directory>/AGENTS.claude.md`。空でもよい。例: `projects/example/AGENTS.md`、`projects/<project-group>/<project>/AGENTS.md`）があることを確認する（無ければ先に PR で `main` に置いてから進める。`init` は対象ファイルが `main` に無いと失敗する）。
- 置き換え前のプロジェクト指示の中身が設定リポジトリに無いときは、置き換えると消える。残したい中身があるときは、先に設定リポジトリの `AGENTS.md`（Claude Projects 専用ルールを分けるときは同じ階層の `AGENTS.claude.md`）に PR で入れて `main` に merge してから手順 3 以降を行う。
- `init` は実行のたびに設定リポジトリの `origin` から `main` を取得してから `<directory>/AGENTS.md`（`schemaVersion: 2` では `<directory>/AGENTS.claude.md` も対象）を確認する。そのため PR を merge した直後に続けて `init` してよい。

1. 利用者にプロジェクトのディレクトリ `<directory>` を確認する。`<directory>` は `projects/` で始まる設定リポジトリ内のディレクトリ（例: `projects/example`、`projects/<project-group>/<project>`）である。`projects/` で始まらないと `init` は使い方の行を出して終了コード 2 で止まる。
2. 今のプロジェクト指示が空でなければ、その全文をそのままファイルに書き出す（例: `/tmp/current-instructions.md`）。
3. `projects-core init --repo <owner>/<name> --project <directory> --current <file>` を実行する（今のプロジェクト指示が空なら `--current` は付けない）。
   - `--current` で渡した全文は `current.md` に残る。設定されていない状態（`init --remove` の後や最初）から `init` したときは、`--current` で渡した全文を `before-init.md` に書き（前からあれば書き換える）、`--current` を付けなかったとき（今の指示が空のとき）は空の `before-init.md` を書く。すでに設定されているプロジェクトでもう一度 `init` したとき（ディレクトリを直すときなど）は `before-init.md` を変えない。hook による置き換えと `init --remove` でも `before-init.md` は変わらず消えない。つまり `before-init.md` には `projects-core` に切り替える直前の指示が残る。
   - `--current` のファイルが空・無い・UTF-8 でないときは失敗し、何も書かれない。
   - `init` を実行すると前の依頼の記録（`requested`、`applied-sha`）が消え、`--current` を付けなければ `current.md` も消えるので、ディレクトリを直すためにもう一度 `init` したときや、切り戻した後にもう一度 `init` したときも、次の `reflect` で置き換えの依頼が出る。
4. `projects-core reflect` を実行する。1行目は結果である。1行目が `反映 <sha>（依頼した）` のときだけ、2行目以降の依頼文（`next.md` を `Read` して全文を `instructions` に入れ、`update_project_settings` を呼ぶ手順）どおりにコーディネーターが置き換える（スレッドが実行した場合は2行目以降の依頼文を変えずにそのままコーディネーターに渡す）。置き換えると hook `config-sync` が `原文:` 行の SHA を記録する。1行目が `反映 <sha> 上限超え` のときは置き換えず、2行目以降の知らせ（16,000 文字を超えたので反映しておらず、設定リポジトリで削る PR を出す旨）を利用者に伝える。
5. 下の「毎時の反映」を定期的に動かす仕組みを用意する。毎時の定期実行（Scheduled task）を「skill『config-sync』の『毎時の反映』に従う」で作るか、そのプロジェクトでほかの毎時の処理とまとめて動かす運用ならその手順に従う。変わっていない回は1行で終わるため、モデルは小さいモデルでよい。

## 毎時の反映

毎時の定期実行（Scheduled task）のスレッドが行う。

1. `projects-core reflect` を1回実行する。
2. 1行目をそのままこの回の結果として返す。1行目は次のいずれかである。
   - `反映 未設定`（`init` していない。何もしない）
   - `反映 変わりなし <sha>`
   - `反映 変わりなし <sha>（設定移行を依頼した）`（古い設定構成を検出し、2行目以降に修正依頼文を出力）
   - `反映 <sha>（依頼した）`
   - `反映 <sha> 依頼済み`（3時間以内に依頼済み。何もしない）
   - `反映 <sha> 上限超え`
   - `反映 <sha> 設定移行待ち（依頼した）` / `反映 <sha> 設定移行待ち（依頼済み）`
   - `失敗: …`
3. 2行目以降があれば、その文を変えずにそのままコーディネーターに送る（`反映 <sha>（依頼した）` のときは置き換えの依頼、`反映 <sha> 上限超え` のときは 16,000 文字の上限を超えた旨の知らせ、`設定移行を依頼した`・`設定移行待ち（依頼した）` のときは設定リポジトリの移行 PR 作成依頼）。依頼文の再送は `reflect` が決めるため、スレッドは自分で再送しない。`反映 <sha>（依頼した）` の後、3時間たっても置き換えを確認できなければ `reflect` が依頼文を1回だけ出し直し、その再送からさらに3時間たっても確認できなければ `失敗:` を返す。最初の依頼から6時間以上たってから次の `reflect` が動いたときは、再送せずに `失敗:` を返す。
4. 1行目が `失敗:` で始まるときは、その行を利用者に見える形で報告する。

- 置き換えの可否は判定しない。`main` に merge された内容はレビュー済みとして扱う。

## 切り戻し

コーディネーターが行う。

1. `projects-core init --remove` を実行する。設定リポジトリとの対応が消え、以後の `reflect` は `反映 未設定` になる。`previous.md` があれば `直前の指示: <path>`、`before-init.md` があれば空でも `切り替え前: <path>` を出力する（どちらのファイルも消さない）。
2. 戻したい指示のファイル（直前の指示に戻すなら `直前の指示:` のパス、`projects-core` に切り替える前の指示に戻すなら `切り替え前:` のパス）を `Read` し、その全文を `instructions` に入れて `update_project_settings` を呼ぶ。`切り替え前:` のファイルが空なら、`instructions` を空文字にして `update_project_settings` を呼ぶ（切り替える前の指示が空だったため）。
3. 毎時の定期実行（Scheduled task）を止める。

- `previous.md` は置き換えのたびに直前の全文で上書きされる。`projects-core` に切り替える直前の指示は `before-init.md` にだけ残る。

## 設定リポジトリを変える PR

設定リポジトリに PR を出すスレッドが行う。

- 指示（ルート、プロジェクトグループ、プロジェクトのディレクトリの `AGENTS.md`・`AGENTS.claude.md`）や `projects-core.json` を変える PR を出す前に、設定リポジトリの clone のルートで `projects-core instruction-size`（`origin` から `<owner>/<name>` を取れない環境では `--repo <owner>/<name>` を付ける）と `projects-core check-config --strict` を実行し、全プロジェクトが 16,000 文字以下かつ設定構成に問題が無いことを確認する。
