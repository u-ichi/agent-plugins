# スレッドへの入れ直しの hook

`projects-core` の hook のうち、会話に入っている指示（プロジェクト指示、skill などの plugin の Markdown）を今の本文に保つ物の説明である。`projects-core hook instruction-refresh` が受け持ち、設定は無い。初期設定（skill `config-sync`）をしていないプロジェクトでも動く。

この hook の役割は次の3つである。

1. compact の後に、claude.ai のプロジェクト（Claude Projects）の今のプロジェクト指示の全文と、使っている plugin の Markdown の今の本文を戻す。compact の仕様によって要約の言い換えだけになる物（プロセスの再開が無くても compact のたびに起きる）を入れ直す。`Skill` ツールで読み直せる `SKILL.md` と、前の compact より後に読んでいないファイルは、本文を戻さずに名前だけを知らせる。
2. Claude Projects の会話中に、同期された plugin の Markdown が新しいバージョンになったら、`Skill` ツールで呼んだ skill の `SKILL.md`（`tool_response` に本文が入らない Claude Code の `isMeta: true` 配信を含む）と全文を読んだファイルの変わった行を差し込む。プロジェクト指示の末尾の `原文: <owner>/<repo>@<SHA>` が変わったときも、変わった行を差し込む。今の本文が会話に入っていれば差し込みは不要になる。分割して差し込んでいる途中なら、残りの差し込みを打ち切る。
3. プロセスの再開をはさんだ compact の後に Claude Code の不具合で付け直されない skill のうち、今の作業で使うものを `Skill` ツールで呼び直すよう求める。

差し込む文は会話の文脈の枠を使い、次の compact を早める。1つの会話の2回の compact を調べたところ、差し込んだ plugin の Markdown は約15万文字だった。2回目の compact の後には、`Skill` ツールで呼び直せる `SKILL.md` が約4万文字、前の compact より後に読んでいないファイルが約5万文字あった。そのため、今の作業に要る本文が会話から失われない範囲で、差し込む量を減らしている。

Go のバイナリ `projects-core` のサブコマンド `hook instruction-refresh` として動く（実装は `go/internal/hooks/instructionrefresh/`）。hook は失敗しても会話を止めず、読めない物があれば何もしない。サブエージェントのイベントでは何もしない。

## compact の仕様でプロジェクト指示と読んだ plugin の Markdown が無くなる問題

検証の詳しい方法と結果は [プロジェクト指示の入れ直しの検証結果](verification-project-instructions.md) にある。

### 何が起きるかと原因

claude.ai のプロジェクト（Claude Projects）だけにある「プロジェクト指示」は、compact が起きると全文が会話から無くなり、書き方などのルールが落ちる。不具合ではなく compact の仕様（要約の性質）によるものである。compact は会話全体を要約に置き換え、プロジェクト指示は会話の最初のメッセージにしか入らないため、要約の中の言い換えだけが残る。プロセスの再開が無くても compact のたびに起きる。

会話の途中で読んだ plugin の Markdown（skill の references や playbook など、手順を書いた物）も compact で要約に置き換わる。Claude Code は compact の直後に、読んだか編集したファイルのうち最近更新された5つまでを読み直し、5,000 トークンを超えるファイルはパスだけになる（[Claude Code 公式文書（Context window）](https://code.claude.com/docs/en/context-window.md)）。それ以外は要約の言い換えだけが残る。

`CLAUDE.md` は Claude Code が compact の後に自分で入れ直すため、この hook の対象外である。

### この hook の対処

#### プロジェクト指示

Claude Code の compact では PreCompact、要約の作成、SessionStart（`source` が `compact`）、PostCompact の順に処理が進む。利用者がファイルを用意してパスを設定する必要は無い。

`SessionStart`（`source` が `compact`）の hook は次の順にプロジェクト指示を取り出し、前置きを付けて `additionalContext` で出力する。いずれも取れなければ何もしない。

1. 状態ファイルと同じフォルダの `<session_id>.sources.json` に `{"instructions": {"path": "<絶対パス>"}}` があれば、そのパスが指すファイルの今の全文を使う。このファイルはこの hook ではなくほかの hook が書く（会話の途中でプロジェクト指示を新しい本文に差し替える hook が、元のファイルを知らせるため）。読めないか空のときは次へ進む。
2. transcript の最初の `user` の行にあるプロジェクト指示のブロックの中身を使う。中身の `原文:` のリポジトリが `/mnt/project-files/projects-core/current.md`（今の設定の全文。フォルダは環境変数 `PROJECTS_CORE_DIR` で変えられる）の `原文:` と同じなら、代わりに `current.md` の全文を使う。会話が始まった後に変わった指示を、古い本文に戻さないためである。
3. transcript から取れないときは、`UserPromptSubmit` の hook が状態ファイルに保存した内容を使う。transcript のファイルが無い環境のために、`UserPromptSubmit` の hook は `prompt` に同じ形のブロックがあれば中身を状態ファイルに保存する（新しい物で上書きする）。

transcript の `user` のテキストや `prompt` からプロジェクト指示のブロックとして数えるのは、テキストの先頭にある `<project-instructions nonce="...">`、または先頭の `<session-context nonce="...">` の中で行頭にある最初の `<project-instructions nonce="...">` から、同じ nonce の閉じタグ `</project-instructions nonce="...">` までの中身（タグと前後の空白を除く）だけである。nonce が違う閉じタグでは切らない。テキストのブロックごとに別々に読み、本文の途中に引用されたタグと、hook が差し込んだ文脈（`hook_additional_context`）の中のタグは数えない。

Claude Code は hook 1つの追加の文脈を UTF-16 の単位で 10,000 文字で切るため、9,000 単位を超えるときは2つの hook に分けて出力する。2つでも入らない長さのときは、全文を状態ファイルと同じフォルダの `<session_id>-instructions.md` に書き、そのファイルを Read で読み直すよう求める文だけを出す。

`CLAUDE.md` は対象外である。

#### 読んだ plugin の Markdown

- `PostToolUse` の hook が全文を読んだ Markdown を状態ファイルに記録する。全文を読んだと数えるのは、`offset`・`limit` なしの `Read` ツールと、Bash の `cat` などで出力にファイルの全文がそのまま出た読み取りである。出力が切り詰められた物や一部だけの読み取りは数えない。
- 対象は、実パスが `~/.claude/plugins` の下にある Markdown と、`Skill` ツールの結果の `Base directory for this skill:` の行が示すフォルダの下にある Markdown である。`Read` ツールや Bash の `cat` で全文を読んだ `SKILL.md` もほかの Markdown と同じ条件で記録する（`Skill` ツールでは呼べず、`SKILL.md` を `Read` で読む skill があるため）。`Skill` ツールで呼んだだけの skill の `SKILL.md` は2つ目の問題の対処で戻すため、記録しない。
- `SessionStart`（`compact`）で、状態ファイルに記録した Markdown に加えて、transcript にある全文の読み取りも戻す対象にする。Bash のコマンド置換でパスを決めた `cat` でも、標準出力に Markdown の全文があれば対象に含める。そのうち次の2つは本文を戻さず、次の `PreToolUse` で名前を1回だけ知らせ、今の作業で使うものだけを読み直すよう求める。
  - 同期された plugin の `skills/<名前>/SKILL.md` で、`Skill` ツールで呼べる物（frontmatter に `disable-model-invocation: true` が無い物）。
  - 前の compact の後にこの hook が戻し、それから一度も全文を読んでいない物。使い続けているファイルでも、戻した本文を会話の中で見ているだけなら読み直しが記録に残らないため、この2回目の compact では名前だけになる。
- `PreToolUse` の hook が戻す対象から次の3つを除き、残りのファイルの今の本文を `additionalContext` で差し込む。1回に 9,000 UTF-16 単位まで差し込み、入らない分は次の tool の呼び出しで続ける。差し込みの途中でファイルの内容が変わったときは、今の本文の最初から差し込み直す。
  - 最後の `compact_boundary` の行の後に、`attachment.type` が `file` でそのパスの attachment があり、行がファイル全体を示していて（`startLine` が 1 で `numLines` が `totalLines` と同じ）、中身が今のファイルの本文と同じ物（Claude Code が今の全文を付け直した物）。パスだけの `compact_file_reference` や、一部だけの物、更新前の本文の物は付け直されていない物として扱い、今の本文を差し込む。付け直された本文の sha256 は状態ファイルに残す。
  - compact の後に同じ見方で全文を読み直した物。
  - Claude Code か `Skill` ツールで本文が戻った skill の `SKILL.md`（同じ本文が2回入らないようにするため）。最後の `compact_boundary` の行の後の `invoked_skills` の attachment で付け直された skill については `skills[].content` の1行目の `Base directory for this skill:` の行が示すフォルダの `SKILL.md` を、compact の後に `Skill` ツールで呼び直した skill についてはその `SKILL.md` を除く。
- その `PreToolUse` の tool が戻す対象のファイルを `offset`・`limit` なしの `Read` で読むときは、`Read` の結果と差し込みで同じ本文が2回入らないようにそのファイルを差し込まない。`Read` の結果が全文なら `PostToolUse` で戻ったと数え、`Read` が止められたか一部だけのときは次の `PreToolUse` で差し込む。
- transcript が読めないときは、戻す対象を全部差し込む。
- 名前の知らせと差し込む本文を合わせて 10,000 文字を超えるときは、名前の知らせを次の tool の呼び出しに回す。
- どの tool の呼び出しも止めない。hook は `additionalContext` で文脈を足すだけで、`permissionDecision` は返さない（ほかの hook が止める操作と重なって、どの tool も呼べなくなるのを避けるため）。

#### 会話の途中で変わった本文

会話にある本文の sha256 が今のファイルと違えば、変わった行だけを差し込む。`-` の行は消えた行、`+` の行は増えた行、`@@` の行は変わった場所の見出し、空白で始まる行は `+` の行の直前にある行である。空行だけの変化は差し込まない。

plugin の前のバージョンのフォルダは更新のときに消えるため、会話に入った本文を状態ファイルのフォルダの `texts/<sha256>.md` に残して比べる。前の本文が無いときと、変わった行が今の全文の半分を超えるときは、今の全文を差し込む。

Claude Projects の会話中に同じ skill を `Skill` ツールで呼び直したときは、その skill の差し込みを見送る。`PostToolUse` に本文が無いときは、続く hook で transcript の本文を確認するまで差し込みを保留する。本文を確認できない場合は8回で保留を終える。`isMeta: true` の本文にインラインコマンドの実行結果が含まれる場合は、展開された箇所を除いて配信元の `SKILL.md` と照合し、元ファイルの SHA-256 を記録する。

### 測定結果

合成の場面での測定（169 回）では、プロジェクト指示の全文を入れ直すことで、compact の後のルール違反が平均 13.7 件から 1.5 件に減った。同じ測定では手順書ファイルを読み直させる案は差が出なかった（何もしない実行でもモデルが自分で読み直していた）。この hook は、モデルが自分で読み直さなかった場合にも今の作業に要る本文が会話に入るように、「読んだ plugin の Markdown」の条件に当たるファイルを戻す。

## Claude Code の不具合で skill の本文が付け直されない問題

検証の詳しい方法と結果は [skill の付け直しと呼び直しの検証結果](verification-skill-reattach.md) にある。

### 何が起きるかと原因

Claude Code 2.1.328、2.1.330、2.1.331 で確認した Claude Code の不具合である。プロセスの再開をはさんだ compact で、Skill ツールで呼んだ skill の本文が付け直されない。

Claude Code の compact は、プロセスが持つ「呼んだ skill の一覧」にある skill の本文を compact の後に付け直す。プロセスを終了して同じ会話を再開（resume）すると、この一覧は直前の compact で付け直した内容（それまで compact が無ければ空）に戻る。そのため、再開より前に呼んだ skill が一覧から落ち、次の compact で付け直されない。

![プロセスの再開と compact で skill の本文と Claude Code が持つ一覧が変わる流れ](../images/skill-reattach.png)

図は横が時間の順（skill を呼ぶ、プロセスの終了、再開、compact）、縦が「会話の中の skill の本文」「Claude Code が持つ呼んだ skill の一覧」「モデルから skill が見えるか」の3段である。

Claude Code の中のどの処理を直すべきかは外からは分からない。再開時に一覧を会話の記録から作り直すのか、compact の処理が会話の記録を見るのかは判断できない。

### 起きる条件と起きやすい環境

この不具合は次の順に起きたときに発生する。

1. Skill ツールで skill を呼ぶ。
2. プロセスが終了して同じ会話を再開する。
3. compact が起きる。

再開だけでは skill の本文が会話に残るため害は出ない。同じプロセスの中で compact だけを行う場合も、呼んだ skill は全部付け直される。

この不具合は Claude Code のものであり、プロセスの終了と再開が多い使い方ほど起きやすい。claude.ai のプロジェクト（Claude Projects）では、返信を終えて次の入力を待つ間に Claude Code のプロセスが終了し、次の入力で会話を再開する。観測した会話では、返信を終えてから次の入力まで6分半以上空いた6回の全部で、プロセスが終了して再開していた。`claude -p --resume` を繰り返す使い方や、Claude Code を閉じて `--resume` で続ける使い方でも同じ順になる。

### この hook の対処

この処理はどの Claude Code でも使える。対象はすべての skill である。

`PreToolUse` の hook が transcript を読み、最後の `compact_boundary` の行より前に `Skill` ツールで呼んだ skill のうち、次の両方を満たす物を知らせ、今の作業で使うものだけを `Skill` ツールで呼び直すか、`SKILL.md` を `Read` で読むよう勧める。

- 境目の後の `invoked_skills` に無い
- 境目の後に呼び直されてもいない

これは tool の呼び出しを止めず、`additionalContext` に知らせを足すだけである。知らせは1回の compact ごとに、同じ skill の組み合わせで1回だけ出す（`Skill` と `ToolSearch` の呼び出しでは出さない）。状態ファイルを使えないときは毎回出す。名前は `plugin:skill` の形と、`:` より後ろの名前のどちらで呼んでも同じ skill として照合する。サブエージェントの呼び出しは対象外である。

transcript のファイルが無いときは、`PostToolUse` で記録した `Skill` ツールの呼び出しを使い、compact の後に呼び直されていない物を全部求める（Claude Code が付け直したかが分からないため）。

最後の `compact_boundary` の行の後に Claude Code が `invoked_skills` で付け直した skill については、`Skill` ツールが出す形に合わせて、付け直された本文と今の `SKILL.md` を次の条件で比べる。

- 1行目の `Base directory for this skill:` の行、frontmatter、前後の空白を除く。
- `$ARGUMENTS`、`$ARGUMENTS[n]`、`$n`、`${NAME}` は何にでも合う所として扱う。
- 最後の `ARGUMENTS: ...` の行は有っても無くてもよい。
- `[... skill content truncated for compaction` で切られた本文は先頭部分で比べる。

比べた結果が同じなら差し込まない（本文が二重に入ることはない）。違えば（呼んだ後に skill が更新された場合）、frontmatter を除き `${CLAUDE_SKILL_DIR}` を skill のフォルダで埋めた今の本文と比べ、変わった行を1回差し込む。変わった行が今の本文の半分を超えるときと、付け直された本文が途中で切られているときは、今の本文か残りの部分を差し込む。hook では Claude Code が付け直す本文を止められないため、全文を差し込んだときは更新前の本文と今の本文の両方が会話に入る。その見出しには「付け直された本文の代わりに、これに従ってください」と示す。

ただし、今の `SKILL.md` に `Skill` ツールの引数（`$ARGUMENTS`、`$ARGUMENTS[n]`、`$n`、`${NAME}`）が残っていて展開できないときは、本文を差し込まず、`Skill` ツールで呼び直して引数を展開するよう求める1行だけを出す。

### 観測結果

3つの会話（Claude Code 2.1.328、2.1.330、2.1.331）で同じ欠落を確認した。

1つ目の会話では compact が2回起きた。

- 1回目（2026-11-24）は compact の前に4つの skill を呼んだ。うち2つはプロセスの再開より前、2つは再開の後に呼んだ。付け直されたのは再開の後に呼んだ2つだけだった。
- 2回目（同日）は1回目の後に呼び直しを含め5つの skill を呼んだが、その後にプロセスの再開が5回あった。付け直されたのは1回目に付け直された2つだけで、本文も1回目の時点のままだった。その間に skill が更新されていても更新前の本文が残った。

2つ目の会話でも compact が2回起きた。

- 1回目（2026-11-19、Claude Code 2.1.328）は compact の前に Skill ツールを6回呼び、その間にプロセスの再開が4回あった。compact の後に `invoked_skills` は付かず、skill は1つも付け直されなかった。
- 2回目（2026-11-22、Claude Code 2.1.330）は Skill ツールの呼び出しが累計17回、前の compact からのプロセスの再開が7回あった。付け直されたのは2つの skill だけだった。
- どちらの compact でも、Read ツールで読んだファイルは付け直された。この会話では作業の一覧（TaskCreate）を5件使っていたが、compact の前に全部完了していたため、未完了の作業の一覧が欠落するかは分からなかった。

3つ目の会話（Claude Code 2.1.330、2026-11-23 の compact）では、compact の前に Skill ツールを3回呼び、プロセスの再開が1回あり、compact の後に `invoked_skills` は付かなかった。この会話は未完了の作業（TaskCreate）が1件ある状態で compact したが、作業の一覧にあたる物は compact の後に付いていなかった。

同じプロセスの中で compact した測定では、呼んだ skill が 78 回中 78 回、全部付け直された。

### skill 以外の物

同じ観測（3つの会話、Claude Code 2.1.328、2.1.330、2.1.331）で、compact の直後に Claude Code が会話の記録に付け直した物を比べた。

| compact の後に付け直す物 | プロセスの再開より前の分 | 根拠 |
| --- | --- | --- |
| Skill ツールで呼んだ skill の本文（`invoked_skills`） | 欠落する | 1つ目の会話では2回ともプロセスの再開より前に呼んだ分が付かず、2つ目と3つ目の会話でも同じ欠落を確認した |
| Read ツールで読んだファイル（`compact_file_reference` と `file`） | 欠落しなかった | 1つ目の会話の2回目の compact で5回のプロセスの再開より前に読んだ3つのファイルが3つとも付き、2つ目の会話でも2回とも付け直された |
| ToolSearch で読み込んだ tool の一覧（`compact_boundary` の行の `compactMetadata.preCompactDiscoveredTools`） | 欠落しなかった | 1つ目の会話でプロセスの再開より前に読み込んだ tool が2回目の記録に残っていた |

作業の一覧（TaskCreate で作る物）、plan mode の計画、動いているバックグラウンドの処理の一覧は欠落するかどうか未確認である。作業の一覧については、2つ目の会話では5件とも compact の前に完了しており、3つ目の会話では未完了の作業が1件ある状態で compact したが、作業の一覧にあたる物は compact の後に付いていなかった。ただし Claude Code が作業の一覧を compact の後に付け直す作りかどうかが分からないため、欠落とは判断できない。plan mode の計画と動いているバックグラウンドの処理の一覧は、観測した会話では compact の時点で使っていなかった。

この不具合への対処としてこの hook が補うのは skill だけである。未確認の物は補っていない。

### 確認の方法

Claude Code の更新後にこの不具合が残っているかは、会話の記録（transcript の JSONL）で確認できる。

1. `"subtype": "compact_boundary"` の行を探す。
2. その行より後にある `"type": "attachment"` で `attachment.type` が `invoked_skills` の行を開き、`skills[].name` を確認する。
3. 同じ `compact_boundary` より前にある assistant の `tool_use` のうち、`name` が `Skill` の行の `input.skill` と比べる。

呼んだのに一覧に無い skill が、付け直されなかった skill である。

## 補わないもの

次の3つは補わない。

- 利用者の発言の再掲
- 要約を作るモデルへの指示
- 進捗の一覧の再掲

合成の場面での測定（169 回）では、これらを補っても compact の後のルール違反の数に差が出なかった。

## 状態ファイルと hook

状態ファイルは会話ごとの `<一時フォルダ>/instruction-refresh/<session_id>.json`（環境変数 `TMPDIR`・`TEMP`・`TMP`、`/tmp` などを順に見て最初に書き込めるフォルダ）である。Claude Projects の会話では、会話に入った本文も同じフォルダの `texts/` に、本人だけが読める権限で残す。書き込みは `flock` で排他する。テスト用に限り、環境変数 `INSTRUCTION_REFRESH_STATE_DIR` で状態ファイルの置き場所を変えられる（利用者の設定ではない）。ほかの hook がプロジェクト指示の元のファイルを知らせる `<session_id>.sources.json` も同じフォルダに置く。

`SessionStart`（`compact`）の hook は状態ファイルに compact の記録（キー `compact`）を書く。

```json
{
  "epoch": "<compact ごとに新しい値>",
  "instructions": {
    "path": "<登録されたパス、無ければ null>",
    "sha256": "<戻した本文の sha256>"
  },
  "pending": ["<まだ戻すか決まっていない今のパス>"],
  "delivered": {
    "<今のパス>": "<いま会話にある本文の sha256、今の本文でなければ null>"
  }
}
```

`pending` と `delivered` のパスは plugin の世代のフォルダ（`~gN`）を今の世代に読み替えた物である。`PreToolUse` で決まった物があるたびに書き直す。ほかの hook はこの記録を読んで、同じ本文を二重に入れないようにできる。状態ファイルはこの hook 以外は書かない。古い形式の状態ファイル（`files` の値が `true`）は「見たが、戻ったかは分からない」として読む。

`hooks/hooks.json` に登録する hook は `SessionStart`（matcher `compact`、hook 2つ）、`UserPromptSubmit`、`PreToolUse`（`*`）、`PostToolUse`（`*`）である。

## Claude Code 側で skill の不具合が直ったら

プロセスの再開をはさんだ compact でも、呼んだ skill が全部 `invoked_skills` に入るようになれば、skill の呼び直しを求める処理は何も求めなくなる。この hook は `invoked_skills` を見て判断するため、入れたままでも害は無い。

プロジェクト指示と読んだ plugin の Markdown を戻す処理は compact の仕様への対処であり、不具合とは別なので残る。

## テスト

テストは次のコマンドで実行する。

```sh
python3 -m unittest discover -s plugins/projects-core/tests
```
