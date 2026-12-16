# agent-plugins

[@u1](https://x.com/u1) が公開する、AI エージェント向け plugin のリポジトリ。各 plugin は Claude Code の plugin 形式と [Agent Plugins](https://agent-plugins.org/)（Codex、Cursor、GitHub Copilot など）の両方に対応している。中身の skill は [Agent Skills](https://agentskills.io/) の `SKILL.md` であり、どちらの環境からも同じファイルを参照する。

| plugin | 概要 |
|---|---|
| [figure-docs](plugins/figure-docs) | 図を表示できる返信と文書で図を先に考えて描く skill。事業の図112種と開発の図38種の見本を備える。詳しくは [plugin の README](plugins/figure-docs/README.md) |
| [referent-first](plugins/referent-first) | 名前より先に実体を決め、不要な造語、作業ラベル、短縮語、同じ物の言い換えを防ぐ skill。対象文書では7列の対応表を本文より先に別ファイルに保存してから書く手順を備える。詳しくは [plugin の README](plugins/referent-first/README.md) |
| [projects-core](plugins/projects-core) | 自分の GitHub の設定リポジトリの `main` の内容を、Claude Projects のプロジェクト指示とスレッドに自動で適用し続ける plugin。ルート・プロジェクトグループ・プロジェクトの `AGENTS.md` を順につないで毎時プロジェクト指示に入れ、スレッドの途中で変わったプロジェクト指示と skill や、compact で要約に置き換わった中身をそのスレッドに入れ直す。詳しくは [plugin の README](plugins/projects-core/README.md) |
| [orca-projects](plugins/orca-projects) | ローカルの Orca 上で Claude Projects と同じプロジェクト運営（コーディネーター Bot と目的別スレッドの分業、`claude`・`codex`・`antigravity`・`pi` の4エージェント起動と連絡、件名・チェックリスト管理、600秒超ターンの完了監視、時刻指定の再開予約）を提供する CLI・stdio MCP サーバー・常駐デーモン。詳しくは [plugin の README](plugins/orca-projects/README.md) |
| [projects-core2](plugins/projects-core2) | 設定リポジトリの `main` の内容を、Claude Projects と Orca（`orca-projects`）のプロジェクト指示・スレッド（`claude`・`codex`・`agy`・`pi`）へ自動で反映し続ける plugin。階層ごとの `AGENTS.md`（および環境別の `AGENTS.claude.md`・`AGENTS.orca.md`）を連結して実経路ごとの上限を検査し、スレッド実行中の指示・skill 更新と compact 後の復元を行う。詳しくは [plugin の README](plugins/projects-core2/README.md) |
| [publicar](plugins/publicar) | API キーと `publicar-client` で HTML・ZIP をデプロイする `publicar-deploy` と、公開 URL のコメント対応とローカル HTML の修正を進める `publicar-comment-loop` を含む plugin。意図しない skill の連鎖起動を抑止する hook を備える。詳しくは [plugin の README](plugins/publicar/README.md) |

## 入れ方

Claude Code：

```sh
/plugin marketplace add u-ichi/agent-plugins
/plugin install <plugin の名前>@u-ichi   # 例: figure-docs@u-ichi
```

claude.ai（Claude のプロジェクトとクラウドセッション）：https://claude.ai/customize/plugins の Add > Add marketplace で `u-ichi/agent-plugins` を追加し、使う plugin を選んで有効にする。

Agent Plugins に対応したツール：`plugins/<名前>/` が plugin のフォルダ（直下に `plugin.json` と `skills/` がある）。追加手順は各ツールの説明に従う。

skill だけを使うとき：`plugins/<名前>/skills/<skill>/` を、使うツールの skill 用フォルダにコピーする。

## ファイル構成

```
.claude-plugin/marketplace.json            Claude Code の marketplace
plugins/<名前>/plugin.json                 Agent Plugins の manifest
plugins/<名前>/.claude-plugin/plugin.json  Claude Code の manifest
plugins/<名前>/skills/<skill>/SKILL.md     両方が参照する skill
plugins/<名前>/README.md                   plugin の説明（仕組みと出力例）
plugins/<名前>/images/                     README で使う画像
```

## ライセンス

MIT（[LICENSE](LICENSE)）。plugin が利用する他者の著作物の表示は、各 plugin の `LICENSES/` にある。
