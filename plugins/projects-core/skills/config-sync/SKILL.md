---
name: config-sync
description: projects-core で Claude Projects の新しいプロジェクトを初期設定するとき、毎時の定期実行で設定リポジトリの main をプロジェクト指示に反映するとき、projects-core の利用をやめて元の指示に戻すとき、設定リポジトリの AGENTS.md・AGENTS.claude.md や projects-core.json を変える PR を出すときに呼ぶ。
---

# config-sync

`Skill` ツールで呼んだときは `${CLAUDE_SKILL_DIR}/../../tools/projects-core` をそのまま実行する。直接ファイルを読んだときなどパスが展開されていない環境では次で探す（以下、本文では `projects-core` と書く）。

```sh
"$(sh -c 'ls -td ~/.claude/plugins/synced/*/projects-core*/tools/projects-core ~/.claude/plugins/cache/*/projects-core*/*/tools/projects-core ~/.claude/plugins/*/*/projects-core*/tools/projects-core ~/.claude/plugins/marketplaces/*/plugins/projects-core/tools/projects-core 2>/dev/null | head -1')"
```

- 状態は共有フォルダ `/mnt/project-files/projects-core/`（環境変数 `PROJECTS_CORE_DIR` で変更可）にプロジェクトごとに置かれる。`init` と `reflect` は対象プロジェクトのセッションで実行する。
- `update_project_settings` を呼べるのはコーディネーター（project chat）だけである。スレッドは自分で呼ばず、出力された依頼文をそのままコーディネーターに渡す。

## 新しいプロジェクトに入れる

設定リポジトリの `origin/main` を取得できる対象プロジェクトのセッションで行い、`update_project_settings` による置き換えだけをコーディネーターが行う。

- 前提：プロジェクトの Repositories に設定リポジトリ `<owner>/<name>` が入っており、`main` に `<directory>/AGENTS.md`（`projects-core.json` が `schemaVersion: 2` なら `<directory>/AGENTS.claude.md` でも可、空ファイル可）があること。無ければ先に PR を `main` に merge する。置き換え前のプロジェクト指示に残したい内容がある場合も、先に設定リポジトリへ PR で入れて `main` に merge してから進める。

1. 利用者に設定リポジトリ内の対象ディレクトリ `<directory>`（`projects/` で始まるパス。例: `projects/example`、`projects/<project-group>/<project>`）を確認する。
2. 今のプロジェクト指示が空でなければ全文をそのまま一時ファイル（例: `/tmp/current-instructions.md`）に書き出し、`projects-core init --reflect --repo <owner>/<name> --project <directory> --current <file>` を実行する（空なら `--current` を省く）。`init --reflect` は `origin/main` を取得して初期設定と切り戻し用の控え保存を行い、続けて初回の `reflect` まで実行する。
3. 出力の1行目が `反映 <sha>（依頼した）` なら、2行目以降の依頼文どおりにコーディネーターが `next.md` を `Read` して `update_project_settings` で置き換える（スレッドで実行した場合は2行目以降を変えずにコーディネーターへ送る）。`反映 <sha> 上限超え` なら置き換えず、2行目以降の通知を利用者に伝える。
4. 毎時の定期実行（Scheduled task）を「skill『config-sync』の『毎時の反映』に従う」で作る（既存の毎時処理にまとめる運用ならそこに含める）。

## 毎時の反映

毎時の定期実行のスレッドが行う。`main` に merge された内容はレビュー済みとして扱い、置き換えの可否は判定しない。

1. `projects-core reflect` を1回実行し、出力の1行目をこの回の結果とする。
2. 2行目以降が出力されたとき（`反映 <sha>（依頼した）`、`反映 <sha> 上限超え`、`設定移行を依頼した`、`設定移行待ち（依頼した）`）は、その文を変えずにコーディネーターに送る。未反映時の再送と時間切れ判定は `reflect` が行うため、スレッド自身では再送しない。
3. 1行目が `失敗:` で始まるときは、その行を利用者に見える形で報告する。

## 切り戻し

コーディネーターが行う。

1. `projects-core init --remove` を実行する。出力される `直前の指示: <path>`（直前の反映内容に戻す場合）または `切り替え前: <path>`（`projects-core` 導入前の指示に戻す場合）を選ぶ。
2. 選んだパスのファイルを `Read` し、全文を `instructions` に入れて `update_project_settings` を呼ぶ（`切り替え前:` のファイルが空なら空文字を入れる）。
3. 毎時の定期実行を止める。

## 設定リポジトリを変える PR

設定リポジトリの `AGENTS.md`・`AGENTS.claude.md` または `projects-core.json` を変える PR を出す前に、設定リポジトリの clone のルートで `projects-core verify`（`origin` から `<owner>/<name>` を取れない環境では `--repo <owner>/<name>` を付ける）を実行し、全プロジェクトが 16,000 文字以下かつ設定構成に問題が無いことを確認する。
