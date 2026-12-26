# figure-docs

図を表示できる返信と文書で、図を先に考えて描くための skill。言いたいことを1文に決めて図の形を先に選び、文章は図ごとの要点1行にとどめる。事業の資料（事業企画、マーケティング、市場調査、事業計画）と、開発の説明（設計書、障害の報告、移行の計画、仕組みや案の比較）の両方に使える。

## 何が出るか

同じ依頼（「ペット保険市場に参入すべきかを判断する資料を作って」、数値は架空）に対し、figure-docs なしで作成した場合と、figure-docs を読んで作成した場合の先頭部分の比較。

![figure-docs を読ませない場合と読ませた場合の資料の比較](images/before-after.png)

| | figure-docs なし | figure-docs あり |
|---|---|---|
| 節の見出し | 「市場の大きさと伸び」のような題名 | 「市場の大きさと伸び率」のように役割と論点を示す読点なしの短い名詞句にして名詞で終え、「市場は年11%で伸びている」のような言いたいこと1文を見出し直後か図の直後の要点の行に書く |
| 図 | 1つ（ほかは横棒と表） | 7つ（節ごとに1つ。散布図、ガント、因果の矢印の図など） |
| 表 | 4つ | 0 |
| 見えている文字 | およそ1,770字 | およそ490字（詳細は折りたたむ） |

## 対象の範囲

- **対象にする出力先**：図を表示できる出力先で、図を先に考えて出すときに使う。対象は、返信の中に SVG や HTML を描くツールがある返信、Mermaid を表示できる返信、HTML・Markdown（Mermaid）・Word・PDF の文書、Artifact。図や絵を求められたときも上の出力先で表示される図で描く。コードブロックの内外を問わず、文字・矢印・罫線などの記号を並べて描く図は返信でも文書でも使わない。
- **対象外の出力先**：次の出力先は対象外とする。
  - 図を表示できないチャットなど、図を表示できない出力先。図や絵を求められたときも図のコードや文字・矢印・罫線などの記号を並べて描く図を書かず、文章で書く。
  - PR の説明、issue、そのコメント。図を表示できるかに関係なく、この skill の対象外とする。
- **この skill が決めないこと**：文書を作るか、文書の形式、置き場所は、それぞれの出力先のルールや依頼、ほかの skill が決める。PR と issue に図を描くかと、図をどこに置くかもこの skill では決めず、それぞれのリポジトリやほかの skill が決める。この skill は図を先に考えて描くことだけを扱う。

## 図を描く手順

skill を読んだエージェントは、図を描くときに次の順で進める。図の形から先に決めず、文章は図を描いた後に足す。

```mermaid
flowchart LR
  A["言いたいことを1文に決める"] --> B["何を比べるかで分類を決める"]
  B --> C["見本からその分類の形を選ぶ"]
  C --> D["描き方を選んで図を描く"]
  D --> E["要点1行を添え、詳細は折りたたむ"]
  E --> F{"文章を消し、要素名と値だけにしても伝わるか"}
  F -- "伝わらない" --> C
```

描き方は、次の順で最初に当てはまるものを選ぶ。

1. Artifact 側にその形の描き方があればそれを使う（Artifact のツールが作れる種類や、`artifact-design`、`artifact-diagramming`、`dataviz` などの skill）。
2. Artifact、HTML、Word、PDF と、返信の中に SVG や HTML を描くツールがあるチャットの返信では、見本をもとに SVG（または HTML と SVG）で描く（配置と色を読みやすさに合わせて決められるため）。位置の計算が必要な図（Sankey、Treemap など）と地図は、d3 などで計算した結果や簡略化した境界データを SVG として埋め込む。
3. SVG や HTML を描くツールが無く Mermaid を表示できるチャットの返信と、Mermaid を表示できる Markdown の文書では、表示できる種類の Mermaid で描く。

日本語は図やグラフの中も含めてゴシック体にし、HTML では Google Fonts の Noto Sans JP を読み込む。図の中の文字は、何を指すか分かる要素名、何の値か分かる値、数語の注記にとどめ、文章は図の下の要点1行か、折りたたんだ詳細に置く。

## 図の分類と見本

見本には、図ごとに名前、形（何をどの軸・位置・線・色で描くか）、使う場面、最小の SVG をまとめている。開発の図には、描ける Mermaid の種類も添えてある。

### 事業の図（112種）

数値のある図の分類と名前は Financial Times Visual Vocabulary（MIT）に基づく。見本の全体は [references/business.html](skills/figure-docs/references/business.html)。

| 分類 | 使う場面 | 図の例 |
|---|---|---|
| 差（6） | 0、目標、平均などの基準からの上下 | Diverging bar、Bullet chart、Tornado chart |
| 相関（6） | 2つ以上の値の関係 | Scatterplot、Bubble、BCG matrix |
| 順位（7） | 並びの中の位置 | Ordered bar、Slope、Pareto chart |
| 分布（9） | 値がどこにどれだけ集まっているか | Histogram、Boxplot、Football field |
| 時間での変化（17） | 傾向の変わり方 | Line、Fan chart、Cohort retention heatmap、S字の普及曲線 |
| 内訳（12） | 全体を要素に分ける | Stacked column、Treemap、Waterfall、Marimekko、KPIツリー |
| 大きさ（10） | 数えた量の比較 | Bar、Paired bar、Isotype |
| 地理（8） | 場所や地域の違い | Basic choropleth、Flow map、Scaled cartogram |
| 流れ（4） | 状態や場所の間を動く量 | Sankey、Chord、Network |
| 数が無い論点（33） | 位置づけ、枠組み、手順、関係、因果、判断、前と後 | 2x2、ロジックツリー、スイムレーン、フィッシュボーン、SWOT、ビジネスモデルキャンバス |

![事業の図の見本112種](images/figures-business.png)

### 開発の図（38種）

見本の全体は [references/dev.html](skills/figure-docs/references/dev.html)。分類は C4 model、UML、arc42、DDD、STRIDE、SRE の定番から選んだ。

| 分類 | 見せること | 図の例 |
|---|---|---|
| 構造（9） | 何がどのサービス・プロセス・ファイルでできていて、依存の向きはどうか | System Context、Container diagram、Layer diagram、Class diagram |
| やりとり（3） | 誰が誰にどの順で何を頼むか | Sequence diagram、Dynamic diagram、Event storming |
| 状態と手順（5） | 状態の変わり方、処理の分かれ | State machine、Flowchart、Screen flow |
| データ（5） | 何がどこに入り、どう流れるか | ER diagram、Data flow diagram、脅威モデルの DFD |
| 配置（3） | どこで動き、どの境界をまたぐか | Deployment diagram、クラウドの構成図、信頼の領域 |
| 時間（4） | いつ何が起き、どの順で進むか | 障害のタイムライン、Git graph、CI/CD pipeline |
| 変更（3） | 前と後の違い、移す順 | 変更の前と後、段階ごとの連作、段階的な公開 |
| 性能と信頼性（4） | どこで時間を使い、どれだけ失敗してよいか | Trace のタイムライン、Flame graph、エラーバジェットの消費 |
| 判断（2） | 案の比べ方と選んだもの | 設計案の比較表、Requirement diagram |

役割ごとの手順（スイムレーン）、期間の計画（ロードマップ、ガント）、条件の分かれ（判断の木）、原因の分解（なぜの木、フィッシュボーン）、量の流れ（Sankey）は、事業の図の見本にある形を使う。

開発の図では、次の基準も守る。

- 1枚の図の四角は6つまでとし、ほかの四角とつながらない四角は描かない。
- 矢印には渡す内容（呼び出し、データ名、方式）を書く。
- サービス・プロセス・ファイルが3つ以上増える構成や3段階以上の移行は、段階ごとに1つずつ足す連作にする。
- 変更の前と後は同じ配置で並べ、追加を緑、削除を赤の点線、変更を太線で示す。

![開発の図の見本38種](images/figures-dev.png)

## 使われる場面

`SKILL.md` の `description` には、図を表示できる返信と文書で図を先に考えて描くことと、仕組み、原因、調査の結果、案の比較、変更の前後、判断の依頼などを説明するときに書き始める前にこの skill を読むことを記している。図を表示できる返信では書く前に図を描いて構造を確かめ、返信の中に SVG や HTML を描くツールがあれば SVG・HTML、無ければ Mermaid で描く（`SKILL.md` の「説明の返信」）。図を表示できないチャットなどの出力先と、PR の説明・issue・そのコメントは対象外とする。これに該当する依頼を受けたとき、エージェントがこの skill を読み込む。

## ファイル構成

```
plugin.json                                        Agent Plugins の manifest
.claude-plugin/plugin.json                         Claude Code の manifest
skills/figure-docs/SKILL.md                        skill の本文（対象の範囲、選び方、分類、描き方のルール）
skills/figure-docs/references/business.html        事業の図の見本
skills/figure-docs/references/dev.html             開発の図の見本
skills/figure-docs/scripts/stepper.mjs             論点を切り替える返信内 HTML 図の生成スクリプト
skills/figure-docs/scripts/check-reply-figure.mjs  対話コンソールの返信内インライン HTML 図の3幅評価スクリプト
LICENSES/FT-Visual-Vocabulary.txt                  FT Visual Vocabulary の著作権表示
images/                                            この README で使う画像
```

インストール手順はリポジトリの [README](../../README.md#入れ方) を参照。

## ライセンス

MIT。事業の図の分類と名前は Financial Times Visual Vocabulary（MIT）に基づく。著作権表示は [LICENSES/FT-Visual-Vocabulary.txt](LICENSES/FT-Visual-Vocabulary.txt)。
