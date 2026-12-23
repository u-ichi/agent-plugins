# スレッドへの入れ直しの hook

`projects-core` の hook のうち、会話に入っている指示（プロジェクト指示、skill などの plugin の Markdown）を今の本文に保つ物の説明である。`projects-core hook instruction-refresh` が受け持ち、設定は無い。初期設定（skill `config-sync`）をしていないプロジェクトでも動く。

この hook の役割は次の3つである。

1. compact の後に、claude.ai のプロジェクト（Claude Projects）のプロジェクト指示の全文と、直近の区間で全文を読んだ plugin の Markdown（`Skill` ツールで呼び直せる skill の `SKILL.md` を除く）の今の本文を戻す。compact の仕様によって要約の言い換えだけになる物（プロセスの再開が無くても compact のたびに起きる）を入れ直す。
2. Claude Projects の会話中に、同期された plugin の Markdown が新しいバージョンになったら、`Skill` ツールで呼び直せる skill については更新された旨と呼び直しを求める1行だけを出し、それ以外の全文を読んだファイルについては新しい本文を差し込む。プロジェクト指示の末尾の `原文: <owner>/<repo>@<SHA>` が変わっても、`原文:` の SHA 以外の本文が変わっていなければ差し込まない。`SKILL.md` も frontmatter だけが変わって展開後の本文が同じなら通知も差し込みもしない。分割して差し込んでいる途中で全文を読み直したときは、残りの差し込みを打ち切る。
3. プロセスの再開をはさんだ compact の後に Claude Code の不具合で付け直されない skill（直前の区間で使われていたもの）について、Skill ツールでの呼び直しを求める。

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
2. transcript の最初の `user` の行からプロジェクト指示のブロックを取り出す。
3. transcript から取れないときは、`UserPromptSubmit` の hook が状態ファイルに保存した内容を使う。transcript のファイルが無い環境のために、`UserPromptSubmit` の hook は `prompt` に同じ形のブロックがあれば中身を状態ファイルに保存する（新しい物で上書きする）。

Claude Projects では transcript または状態ファイルから取り出した指示と `/mnt/project-files/projects-core/current.md` の `原文:` を比べる。`PROJECTS_CORE_DIR` があればそのフォルダの `current.md` を読む。両方の `原文:` が同じリポジトリを指すときは `current.md` の全文を使う。Claude Projects が指示の上に付けた1行は残す。`init --remove` で設定を解除した後、リポジトリが違うとき、どちらかに `原文:` が無いとき、`current.md` を読めないときは取り出した指示をそのまま使う。

transcript の `user` のテキストや `prompt` からプロジェクト指示のブロックとして数えるのは、テキストの先頭にある `<project-instructions nonce="...">`、または先頭の `<session-context nonce="...">` の中で行頭にある最初の `<project-instructions nonce="...">` から、同じ nonce の閉じタグ `</project-instructions nonce="...">` までの中身（タグと前後の空白を除く）だけである。nonce が違う閉じタグでは切らない。テキストのブロックごとに別々に読み、本文の途中に引用されたタグと、hook が差し込んだ文脈（`hook_additional_context`）の中のタグは数えない。

Claude Code は hook 1つの追加の文脈を UTF-16 の単位で 10,000 文字で切るため、9,000 単位を超えるときは2つの hook に分けて出力する。2つでも入らない長さのときは、全文を状態ファイルと同じフォルダの `<session_id>-instructions.md` に書き、そのファイルを Read で読み直すよう求める文だけを出す。

分割するときは最初の `SessionStart` で続きも作り、状態ファイルに保存する。途中で `current.md` が変わった場合は続きの出力を終えてから更新後の全文を差し込む。

#### 読んだ plugin の Markdown

- `PostToolUse` の hook が全文を読んだ Markdown を状態ファイルに記録する。全文を読んだと数えるのは、`offset`・`limit` なしの `Read` ツールと、Bash の `cat` などで出力にファイルの全文がそのまま出た読み取りである。出力が切り詰められた物や一部だけの読み取りは数えない。
- 対象は、実パスが `~/.claude/plugins` の下にある Markdown と、`Skill` ツールの結果の `Base directory for this skill:` の行が示すフォルダの下にある Markdown である。`Read` ツールや Bash の `cat` で全文を読んだ `SKILL.md` もほかの Markdown と同じ条件で記録する（`Skill` ツールでは呼べず、`SKILL.md` を `Read` で読む skill があるため）。`Skill` ツールで呼んだだけの skill の `SKILL.md` は2つ目の問題の対処で戻すため、記録しない。
- `~/.claude/plugins/.trash/` の下は記録しない。以前の状態ファイルにパスが残っていても復元や更新の対象にしない。同期で plugin が更新されたときは `manifest.json` から現在のフォルダを調べ、同じ plugin の同じ相対パスにある Markdown を現在のパスと本文で1回だけ扱う。
- `SessionStart` は状態ファイルと transcript から全文を読んだ Markdown を探す。Bash のコマンド置換でパスを決めた `cat` では標準出力とファイルの全文を照合する。古いフォルダが `.trash` に移り、状態ファイルも無い場合は、`ls -td` と `head -1` で選んだ plugin の名前と相対パスをコマンドから取り出せれば、`manifest.json` で現在のファイルを探す。`ls` に `2>/dev/null` が付いていても同じように扱う。会話の途中の更新でも標準出力を現在の本文と比べる。
- Claude Code は `SessionStart` の後に `compact_boundary` を書く。2回目以降の `SessionStart` では最後の `compact_boundary` 以降に読んだ Markdown だけを戻す。transcript が無ければ状態ファイルの記録を使う。前回戻した Markdown を直前の区間で読まなかったときは、`PreToolUse` でパスを1回だけ知らせる。`Skill` で呼び直せる `SKILL.md` は、前回 `file` として全文が付け直され、今回は本文も呼び直しの案内も無いときに読み直しを案内する。
- `disable-model-invocation: true` の skill は `Skill` ツールで呼び直せない。それ以外で、会話中に `Skill` で呼んだか `invoked_skills` で付け直された skill は呼び直せるものとして扱う。plugin の `skills/<名前>/SKILL.md` の YAML frontmatter に `name` または `description` がある場合も同じように扱う。
- `PreToolUse` の hook は次のファイルを除き、読んだ Markdown の今の本文を `additionalContext` に差し込む。呼び直せる skill には全文の代わりに呼び直しを案内する。本文と案内と区切りを合わせて1回に 9,000 UTF-16 単位までとし、入らない分は次の tool の呼び出しで続ける。差し込みの途中でファイルの内容が変わったときは、今の本文の最初から差し込み直す。
  - 最後の `compact_boundary` の行の後に、`attachment.type` が `file` でそのパスの attachment があり、行がファイル全体を示していて（`startLine` が 1 で `numLines` が `totalLines` と同じ）、中身が今のファイルの本文と同じ物（Claude Code が今の全文を付け直した物）。パスだけの `compact_file_reference` や、一部だけの物、更新前の本文の物は付け直されていない物として扱い、今の本文を差し込む。付け直された本文の sha256 は状態ファイルに残す。
  - compact の後に同じ見方で全文を読み直した物。
  - compact の後に `Skill` ツールで呼び直した skill と、`invoked_skills` で現在の全文が付け直された skill の `SKILL.md`。`skills[].content` の1行目にある `Base directory for this skill:` からパスを特定する。途中で切れていれば続きだけを戻す。更新前の本文なら現在の本文を戻すか、`Skill` で呼び直せる場合は呼び直しを案内する。
- その `PreToolUse` の tool が戻す対象のファイルを `offset`・`limit` なしの `Read` で読むときは、`Read` の結果と差し込みで同じ本文が2回入らないようにそのファイルを差し込まない。`Read` の結果が全文なら `PostToolUse` で戻ったと数え、`Read` が止められたか一部だけのときは次の `PreToolUse` で差し込む。
- transcript が読めないときは、戻す対象を全部差し込む。
- どの tool の呼び出しも止めない。hook は `additionalContext` で文脈を足すだけで、`permissionDecision` は返さない（ほかの hook が止める操作と重なって、どの tool も呼べなくなるのを避けるため）。

状態ファイルが無いときは、最後の `compact_boundary` 以降の transcript から会話に入っている本文を調べる。compact の前なら会話の先頭から調べる。`Read` や Bash の結果に加え、`file` の全文、`invoked_skills` の本文、`hook_additional_context` で戻した全文や更新の案内を使う。プロジェクト指示は分割した出力をつなぎ、`原文:` の SHA だけが違うときは差し込まない。

compact 後の最初の tool の呼び出しより前でも、付け直された skill の本文が更新されていれば `UserPromptSubmit` で更新を知らせる。

Claude Projects の会話中に同じ skill を `Skill` ツールで呼び直したときは、その skill の差し込みを見送る。`PostToolUse` に本文が無いときは、続く hook で transcript の本文を確認するまで差し込みを保留する。本文を確認できない場合は8回で保留を終える。`isMeta: true` の本文にインラインコマンドの実行結果が含まれる場合は、展開された箇所を除いて配信元の `SKILL.md` と照合し、元ファイルの SHA-256 を記録する。

### 測定結果

合成の場面での測定（169 回）では、プロジェクト指示の全文を入れ直すことで、compact の後のルール違反が平均 13.7 件から 1.5 件に減った。同じ測定では手順書ファイルを読み直させる案は差が出なかった（何もしない実行でもモデルが自分で読み直していた）。この hook は、モデルが自分で読み直さなかった場合にも今の本文が会話に入るように、読んだ plugin の Markdown を戻す。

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

`PreToolUse` の hook が transcript を読み、直前の区間（1つ前の `compact_boundary` から最後の `compact_boundary` までの間。初回の compact では最初から最後の `compact_boundary` までの間）で使われていた skill（`Skill` ツールで呼んだか `invoked_skills` で付いていた物）のうち、次の両方を満たす物について、`Skill` ツールでの呼び直しか `SKILL.md` の `Read` を勧める。前の compact の後に付け直されず呼び直されもしなかった古い区間の skill は対象から外す。

- 境目の後の `invoked_skills` に無い
- 境目の後に呼び直されてもいない

これは tool の呼び出しを止めず、`additionalContext` に知らせを足すだけである。付け直されなかった skill の案内は `Skill` と `ToolSearch` の呼び出しでは出さない。`Read` でも読んだ skill の案内は1回の compact につき1回だけ出す。状態ファイルを使えないときは毎回出す。`SKILL.md` のパスから plugin が分かる場合は、別の plugin に同じ短縮名の skill があっても別々に案内する。パスが分からなければ `plugin:skill` とその短縮名を同じ skill として照合する。サブエージェントの呼び出しは対象外である。

transcript のファイルが無いときは、`PostToolUse` で記録した `Skill` ツールの呼び出しを使い、compact の後に呼び直されていない物を全部求める（Claude Code が付け直したかが分からないため）。

最後の `compact_boundary` の行の後に Claude Code が `invoked_skills` で付け直した skill については、`Skill` ツールが出す形に合わせて、付け直された本文と今の `SKILL.md` を次の条件で比べる。

- 1行目の `Base directory for this skill:` の行、frontmatter、前後の空白を除く。
- `$ARGUMENTS`、`$ARGUMENTS[n]`、`$n`、`${NAME}` は何にでも合う所として扱う。
- 最後の `ARGUMENTS: ...` の行は有っても無くてもよい。
- `[... skill content truncated for compaction` で切られた本文は先頭部分で比べる。

付け直された本文が今の全文と同じなら差し込まない。先頭から途中までが一致し、切り詰めを示す行があれば続きだけを差し込む。更新前の本文なら、今の `SKILL.md` が `disable-model-invocation: true` のときは現在の本文を戻す。呼び直せるときは更新を知らせ、`Skill` で呼び直すか `Read` で読むよう案内する。

差し込む本文に展開できない引数が残っていたら本文を出さない。`Skill` で呼び直せるときは引数を展開するよう求め、呼び直せないときは `Read` で読むよう案内する。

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

状態ファイルは `<一時フォルダ>/instruction-refresh/<session_id>.json`（環境変数 `TMPDIR`・`TEMP`・`TMP`、`/tmp` などを順に見て最初に書き込めるフォルダ）に会話ごとに1つ置く。書き込みは `flock` で排他する。テスト用に限り、環境変数 `INSTRUCTION_REFRESH_STATE_DIR` で状態ファイルの置き場所を変えられる（利用者の設定ではない）。ほかの hook がプロジェクト指示の元のファイルを知らせる `<session_id>.sources.json` も同じフォルダに置く。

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

`pending` と `delivered` のパスは plugin の世代のフォルダ（`~gN`）を今の世代に読み替えた物である。呼び直しや `Read` の案内だけを出した `SKILL.md` は `compact.delivered` の値が `null` になる。`PreToolUse` で決まった物があるたびに書き直す。ほかの hook はこの記録を読んで、同じ本文を二重に入れないようにできる。状態ファイルはこの hook 以外は書かない。古い形式の状態ファイル（`files` の値が `true`）は「見たが、戻ったかは分からない」として読む。

`hooks/hooks.json` に登録する hook は `SessionStart`（matcher `compact`、hook 2つ）、`UserPromptSubmit`、`PreToolUse`（`*`）、`PostToolUse`（`*`）である。

## Claude Code 側で skill の不具合が直ったら

プロセスの再開をはさんだ compact でも、呼んだ skill が全部 `invoked_skills` に入るようになれば、skill の呼び直しを求める処理は何も求めなくなる。この hook は `invoked_skills` を見て判断するため、入れたままでも害は無い。

プロジェクト指示と読んだ plugin の Markdown を戻す処理は compact の仕様への対処であり、不具合とは別なので残る。

## テスト

テストは次のコマンドで実行する。

```sh
python3 -m unittest discover -s plugins/projects-core/tests
```
