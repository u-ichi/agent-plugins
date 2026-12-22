---
name: config-sync
description: projects-core でClaude Projects の新しいプロジェクトを初期設定するとき、毎時の定期実行で設定リポジトリの main をプロジェクト指示に反映するとき、projects-core の利用をやめて元の指示に戻すとき、設定リポジトリの AGENTS.md・AGENTS.claude.md を変える PR を出すときに呼ぶ。
---

# config-sync

この文書の `projects-core` は、コマンド `${CLAUDE_SKILL_DIR}/../../tools/projects-core` を指す（`${CLAUDE_SKILL_DIR}` は、この SKILL.md があるフォルダ）。引数を付けずに実行すると使い方が出る。

- `init` と `reflect` は、対象のプロジェクトの中のセッションで実行する。状態を置く共有フォルダ `/mnt/project-files/projects-core/` が、プロジェクトごとに別の場所だからである。
- プロジェクト指示を書き換える `update_project_settings` を呼べるのは、コーディネーター（project chat の Claude）だけである。スレッドはコーディネーターに依頼する。

## 新しいプロジェクトに入れる

そのプロジェクトの中のセッション（コーディネーターでもスレッドでもよい）が行い、プロジェクト指示の置き換えだけはコーディネーターが行う。始める前に、次の4つを確認する。

- プロジェクトの Repositories に、設定リポジトリ `<owner>/<name>` が入っている。
- どのディレクトリをこのプロジェクトに使うかを、利用者に確認した。`projects/` の下のディレクトリ（例：`projects/example`、`projects/<project-group>/<project>`）から選び、以下では `<directory>` と書く。
- 設定リポジトリの `main` に `<directory>/AGENTS.md` がある（空でもよい。`projects-core.json` が `schemaVersion: 2` なら、`AGENTS.claude.md` だけでもよい）。無ければ、先に PR で `main` に置く。
- 今のプロジェクト指示のうち残したい中身が、設定リポジトリに入っている。置き換えると消えるため、無ければ先に `AGENTS.md`（Claude Projects だけのルールは同じ階層の `AGENTS.claude.md`）に入れる PR を `main` に merge する。

1. 今のプロジェクト指示が空でなければ、全文をそのままファイルに書き出す。
2. `projects-core init --repo <owner>/<name> --project <directory> --current <書き出したファイル>` を実行する。今のプロジェクト指示が空なら `--current` は付けない。渡した全文は、切り戻すときのために `before-init.md` に残る。ディレクトリを直すときは、もう一度 `init` を実行する（`before-init.md` は変わらない）。
3. `projects-core reflect` を実行する。2行目以降が置き換えの依頼なら、コーディネーターがその手順どおりに置き換える（スレッドが実行したときは、文を変えずにコーディネーターへ送る）。上限を超えた知らせなら置き換えず、利用者に伝える。
4. 毎時の定期実行（Scheduled task）を、指示「skill『config-sync』の『毎時の反映』に従う」で作る。ほかの毎時の処理とまとめて動かしているプロジェクトでは、その手順に従う。指示が変わっていない回は1行で終わるため、小さいモデルでよい。

## 毎時の反映

毎時の定期実行のスレッドが行う。

1. `projects-core reflect` を1回実行する。
2. 2行目以降があれば、文を変えずにコーディネーターへ送る。
3. 1行目をそのまま、この回の結果として返す。`失敗:` で始まるときは、利用者に見える形で報告する。

`main` に merge された内容はレビュー済みなので、置き換えてよいかは判定しない。置き換えを確認できないときに依頼を出し直すかどうかも `reflect` が決めるため、自分では送り直さない。

## 切り戻し

コーディネーターが行う。

1. `projects-core init --remove` を実行する。以後の `reflect` は何もしなくなり、戻せる指示のファイルのパスが出る。`直前の指示:` は最後の置き換えの前の指示、`切り替え前:` は `projects-core` を使い始める前の指示である。
2. 戻したい方のファイルを `Read` し、全文を `instructions` に入れて `update_project_settings` を呼ぶ。ファイルが空なら、`instructions` を空文字にする。
3. 毎時の定期実行を止める。

## 設定リポジトリを変える PR

`AGENTS.md`・`AGENTS.claude.md`・`projects-core.json` を変えたら、PR を出す前に設定リポジトリの clone のルートで次を実行する。全プロジェクトの指示が 16,000 文字以下で、設定の構成が最新のときだけ、終了コードが 0 になる。

```sh
projects-core instruction-size && projects-core check-config --strict
```
