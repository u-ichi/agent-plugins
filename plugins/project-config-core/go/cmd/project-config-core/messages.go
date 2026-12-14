package main

const (
	claudeRequestText = "main が {sha} に進み、指示が変わりました（{log}。merge された内容のため、判定せずにそのまま反映します）。" +
		"(1) `{next}` をご自身で Read し、その全文をそのまま instructions に入れて、" +
		"update_project_settings をご自身で呼んでください。共有フォルダのほかのファイルは読み書きしないでください。" +
		"読めなければ、読めなかったことだけを返してください。今の指示がすでに同じ中身なら、置き換えずに今の指示の `原文:` の行を返してください。" +
		"(2) 置き換えが通ったら、応答の instructions の最後の `原文:` の行だけを、この依頼を送ったスレッドに message_thread で返してください（記録は hook が書きます）。" +
		"(3) project chat で、指示を {sha} に更新したことと何のための変更かを1行で書いてください。"

	claudeLimitNote = "main {sha} の指示が 16,000 文字の上限を超えた（{characters} 文字）ので反映していません。設定リポジトリで指示を削るか書き直して上限に収める PR を出してください。"

	orcaRequestText = "main が {sha} に進み、指示が変わりました（{log}。merge された内容のため、判定せずにそのまま反映します）。" +
		"(1) `{next}` をプロジェクト指示に反映するため、`orca-projects project update-settings{project_flag} --instructions-file {next}` を実行し、" +
		"続けて `project-config-core record-applied{orca_project_flag}` を実行してください。" +
		"(2) Bot チャットで、指示を {sha} に更新したことと変更内容を1行で記録してください。"

	orcaLimitNote = "main {sha} の指示が {limit} バイトの上限を超えた（{bytes} バイト）ので反映していません。設定リポジトリで指示を削るか整理して上限に収める PR を出してください。"
)
