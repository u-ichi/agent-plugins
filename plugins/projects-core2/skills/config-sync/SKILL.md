---
name: config-sync
description: projects-core2 で Claude Projects または orca-projects の新しいプロジェクトを初期設定するとき、定期実行で設定リポジトリの main をプロジェクト指示へ反映するとき、作業ツリーにプロジェクト指示と skill を紐付けるとき、元の指示に戻すとき、設定リポジトリの指示を変える PR を出すときに使う。
---

# config-sync

コマンドの実体は plugin の `tools/projects-core2` である。`Skill` ツールの出力先頭に `Base directory for this skill: <dir>` があるときは `<dir>/../../tools/projects-core2` を呼べる。Claude Code の plugin インストール先を探して呼ぶときは次のコマンドを使う（以下、本文ではコマンドを `projects-core2` と書く）。

```sh
"$(sh -c 'ls -td ~/.claude/plugins/synced/*/projects-core2*/tools/projects-core2 ~/.claude/plugins/cache/*/projects-core2*/*/tools/projects-core2 ~/.claude/plugins/*/*/projects-core2*/tools/projects-core2 ~/.claude/plugins/marketplaces/*/plugins/projects-core2/tools/projects-core2 2>/dev/null | head -1')"
```

使い方は次のとおりである。

```text
usage: projects-core2 {init --repo <owner>/<name> --project <directory> [--target claude|orca] [--orca-project <name>] [--repo-dir <dir>] [--current <file>] | init --remove [--orca-project <name>] | reflect [--orca-project <name>] [--repo-dir <dir>] [--request-only] | record-applied [--orca-project <name>] [--file <path>] | instructions-unchanged [--orca-project <name>] [--repo-dir <dir>] [ref] | instruction-size [--repo <owner>/<name>] [--target claude|orca|all] [--orca-max-bytes <bytes>] | bind-worktree --cwd <dir> --instructions <file> [--skills-root <dir>] [--project <name>] | bind-worktree --unbind --cwd <dir> | resolve-worktree --cwd <dir> | hook config-sync | hook instruction-refresh [1|2]}
```

状態の保存先は対象環境によって決まる。

- Claude Projects（`--target claude`、デフォルト）: 共有フォルダ `/mnt/project-files/projects-core2/`（環境変数 `PROJECTS_CORE2_DIR`、未指定時は `PROJECTS_CORE_DIR` で変更可能）にプロジェクトごとの状態を置く。`init` と `reflect` は対象プロジェクトの中のセッションで実行する。プロジェクト指示を更新する `update_project_settings` はコーディネーター（project chat の Claude）だけが呼べる。
- `orca-projects`（`--target orca`、`--orca-project <name>` または環境変数 `ORCA_PROJECT` 指定時）: `$ORCA_PROJECTS_DIR/projects/<name>/config-sync/`（`ORCA_PROJECTS_DIR` 未指定時は `~/.local/share/orca-projects/projects/<name>/config-sync/`）にプロジェクトごとの状態を置く。`PATH`（または `ORCA_PROJECTS_BIN`）に `orca-projects` コマンドがあるときは、`reflect` が `orca-projects project update-settings` を直接呼んで適用まで完了する。

## 新しいプロジェクトを初期設定する

設定リポジトリ `<owner>/<name>` の `main` に `<directory>/AGENTS.md`（または環境別の `<directory>/AGENTS.claude.md`・`<directory>/AGENTS.orca.md`）があることを確認してから始める。まだ無い場合は先に PR を出して `main` に merge する。

### Claude Projects の場合

1. 利用者に設定リポジトリ内のディレクトリ `<directory>`（`projects/` で始まるパス。例は `projects/example` や `projects/group/web`）を確認する。
2. 現在のプロジェクト指示が空でなければ、その全文をそのままファイル（例は `/tmp/current-instructions.md`）に書き出す。残したい内容が設定リポジトリに無い場合は、先に設定リポジトリの `AGENTS.md` へ PR で追加して `main` に merge する。
3. `projects-core2 init --repo <owner>/<name> --project <directory> --current <file>` を実行する（現在の指示が空なら `--current` は省く）。初期設定の直前の指示は `before-init.md` に保存される。
4. `projects-core2 reflect` を実行する。1行目が `反映 <sha>（依頼した）` のときは、2行目以降の依頼文どおりにコーディネーターが `next.md` を `Read` して `update_project_settings` を呼ぶ。1行目が `反映 <sha> 上限超え` のときは更新せず、16,000 文字の上限を超えた旨を利用者に伝える。
5. 毎時の定期実行（Scheduled task）を作り、「skill『config-sync』の『定期実行での反映』に従う」で動かす。

### orca-projects の場合

`u-ichi/agent-host` 管理下のホストでは、設定リポジトリの `projects/<P>/settings.md` に `| Orca ホスト | <ホスト名> |` を書いて `main` に merge すると、`agent-host setup apply` が Bot の無人作成（`--ensure-bot --ensure-hourly`）と以下の `init`・`reflect` を自動実行する。手動検証や単体環境で直接実行する場合の手順は次のとおりである。

1. 設定リポジトリ `<owner>/<name>` のローカル clone パス（`init --repo-dir <dir>` で状態に記録可能、未指定時は `PROJECTS_CORE2_REPO_ROOT`・現在の作業ツリー・Linux の `/home/*`・未検出時は一時キャッシュへ clone）と `<directory>` を確認する。
2. `orca-projects project update-settings --project <orca_project> --title <表示名> --config-repo <owner>/<name> --config-project-dir <directory> --bot <orca_project> --ensure-bot --ensure-hourly` でプロジェクト台帳・Orca Bot・毎時自動化を収束させる。
3. 切り替え前の指示ファイルを控えたい場合は `--current <file>` を付けて、`projects-core2 init --repo <owner>/<name> --project <directory> --target orca --orca-project <orca_project>` を実行する。
4. `projects-core2 reflect --orca-project <orca_project>` を実行する。
   - `orca-projects` コマンドが見つかる環境では、`orca-projects project update-settings --project <orca_project> --instructions-file <next.md> --config-repo-dir <clone> --sha <sha>` が自動で実行され、`反映 <sha>（適用した）` で完了する。
   - `--request-only` を付けた場合や `orca-projects` コマンドが `PATH` に無い環境では、`反映 <sha>（依頼した）` と適用コマンドの手順が出力される。コーディネーター（Bot）がその手順を実行した後に `projects-core2 record-applied --orca-project <orca_project>` を実行して適用済み SHA を記録する。

## 定期実行での反映

1. `projects-core2 reflect`（`orca-projects` では `--orca-project <orca_project>` 付き）を1回実行する。
2. 1行目がこの回の結果になる。
   - `反映 未設定`（初期設定前のため何もしない）
   - `反映 変わりなし <sha>`（`orca-projects` では `AGENTS.md` が同じでも新しい commit の skill 同期を実行したうえでこの行を返す）
   - `反映 <sha>（適用した）`（`orca-projects` への直接適用が完了した）
   - `反映 <sha>（依頼した）`（2行目以降の依頼文をそのままコーディネーターへ渡す）
   - `反映 <sha> 依頼済み`（3時間以内に依頼済みのため何もしない）
   - `反映 <sha> 上限超え`（2行目以降の通知をコーディネーターまたは利用者へ伝える）
   - `失敗: …`（利用者に見える形で報告する）

`main` に merge された変更はレビュー済みとして扱い、定期実行側で適用の可否を判断しない。依頼モードでは、最初の依頼から3時間たっても適用を確認できなければ `reflect` が1回だけ再送し、6時間以上経過すると `失敗:` を返す。

## 作業ツリーにプロジェクト指示と skill を紐付ける

ローカルでスレッド用の作業ツリーを作成したときは、作業ツリー内に設定ファイルを置かずにプロジェクト指示と skill ディレクトリを紐付けられる。

- 登録: `projects-core2 bind-worktree --cwd <worktree_dir> --instructions <current.md> [--skills-root <skills_dir>] [--project <orca_project>]`
- 確認: `projects-core2 resolve-worktree --cwd <dir>`（サブディレクトリからも親をたどって JSON を返す）
- 解除: `projects-core2 bind-worktree --unbind --cwd <worktree_dir>`

紐付けられた作業ツリー（およびそのサブディレクトリ）で動く各エージェントは、次のように同じプロジェクト指示と更新を受け取る。

- Claude Code と Codex: `hooks/hooks.json` の `hook instruction-refresh` が初回起動時にプロジェクト指示を差し込み、会話途中の `current.md` や `skills_root` 配下の Markdown 更新、および compact 後の全文復元を行う。
- Antigravity: `hooks/antigravity-hooks.json` の `PreInvocation` hook が初回と `current.md` 更新時に `injectSteps` でプロジェクト指示を差し込む（起動側が初期指示を渡したセッションでは `ORCA_INITIAL_INSTRUCTIONS_REVISION` に `原文:` の `<owner>/<repo>@<sha>` または `sha256:<hex>` を入れると初回の重複差し込みを抑止できる）。
- Pi: `pi/projects-core2.ts` extension が `resources_discover` で `skills_root` を追加し、`before_agent_start` で毎ターンの `systemPrompt` に最新のプロジェクト指示を反映する。

## 元の指示に戻す

1. `projects-core2 init --remove`（`orca-projects` では `--orca-project <orca_project>` 付き）を実行する。設定リポジトリとの対応が解除され、`previous.md` があれば `直前の指示: <path>`、`before-init.md` があれば `切り替え前: <path>` が出力される。
2. 戻したいファイルを読み取り、Claude Projects では `update_project_settings`、`orca-projects` では `orca-projects project update-settings` で指示を戻す（`切り替え前:` のファイルが空なら空の指示に戻す）。
3. 定期実行を止める。

## 設定リポジトリを変える PR の事前検査

ルート、プロジェクトグループ、プロジェクトの `AGENTS.md`（または `AGENTS.claude.md`・`AGENTS.orca.md`）を変える PR を出す前に、設定リポジトリの作業ツリーのルートで次を実行する。

```sh
projects-core2 instruction-size --target all
```

- Claude Projects 向けの上限は 16,000 UTF-16 コード単位、`orca-projects` 向けの上限はデフォルトで 65,536 UTF-8 バイト（`--orca-max-bytes` または `PROJECTS_CORE2_ORCA_MAX_BYTES` で変更可能）である。
- リポジトリ内に `AGENTS.claude.md` または `AGENTS.orca.md` があるときは、`--target` を省略しても自動で両方の上限を検査する。
