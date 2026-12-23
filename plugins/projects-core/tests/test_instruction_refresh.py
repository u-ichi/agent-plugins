import hashlib
import json
import os
from pathlib import Path
import shlex
import subprocess
import tempfile
import unittest


PLUGIN = Path(__file__).resolve().parents[1]
BOUNDARY = {"type": "system", "subtype": "compact_boundary"}
REPLY = "mcp__hearthbot__message_coordinator"
POST_MESSAGE = "mcp__hearthbot__post_message"
POST_WIDGET = "mcp__hearthbot__post_widget"


def calls(*names):
    return {
        "type": "assistant",
        "message": {"content": [
            {"type": "tool_use", "name": "Skill", "input": {"skill": name}}
            for name in names
        ]},
    }


def attachment(kind, **fields):
    return {"type": "attachment", "attachment": {"type": kind, **fields}}


def attached(*names):
    return attachment("invoked_skills", skills=[{"name": name, "path": "SKILL.md"} for name in names])


def user(content, **fields):
    return {"type": "user", "message": {"content": content}, **fields}


def instruction_block(text):
    return f'<project-instructions nonce="0a9F" source="project">{text}</project-instructions nonce="0a9F">'


class HookTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        registered = json.loads((PLUGIN / "hooks/hooks.json").read_text(encoding="utf-8"))["hooks"]
        cls.hooks = {
            event: [group for group in groups
                    if any("hook instruction-refresh" in hook["command"] for hook in group["hooks"])]
            for event, groups in registered.items()
        }

        cache = tempfile.TemporaryDirectory()
        cls.addClassCleanup(cache.cleanup)
        cls.cache = cache.name
        source_hash = subprocess.check_output(
            [PLUGIN / "tools/projects-core", "--source-hash"], text=True,
            env={**os.environ, "XDG_CACHE_HOME": cls.cache},
        ).strip()
        go_dir = PLUGIN / "go"
        goos, goarch = subprocess.check_output(
            ["go", "env", "GOHOSTOS", "GOHOSTARCH"], cwd=go_dir, text=True,
        ).split()
        binary = Path(cls.cache) / "projects-core" / source_hash / f"projects-core-{goos}-{goarch}"
        binary.parent.mkdir(parents=True)
        subprocess.run(
            ["go", "build", "-o", binary, "./cmd/projects-core"], cwd=go_dir, check=True,
            env={**os.environ, "GOOS": goos, "GOARCH": goarch, "CGO_ENABLED": "0"},
        )

    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.home = Path(directory.name).resolve()
        self.transcript = self.home / "transcript.jsonl"
        self.state = self.home / "state"
        self.plugins = self.home / ".claude/plugins"
        self.env = {
            key: value for key, value in os.environ.items()
            if not key.startswith("INSTRUCTION_REFRESH_") and key != "CLAUDE_CODE_PROJECTS_SESSION"
        }
        self.env.update(HOME=str(self.home), XDG_CACHE_HOME=self.cache, CLAUDE_PLUGIN_ROOT=str(PLUGIN),
                        INSTRUCTION_REFRESH_STATE_DIR=str(self.state))

    def run_hook(self, hook, registered, **overrides):
        event = {
            "hook_event_name": hook, "session_id": "session",
            "transcript_path": str(self.transcript), "cwd": str(self.home), **overrides,
        }
        command = registered["command"].replace("${CLAUDE_PLUGIN_ROOT}", str(PLUGIN))
        result = subprocess.run(shlex.split(command), input=json.dumps(event), capture_output=True,
                                encoding="utf-8", env=self.env)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stderr, "")
        return json.loads(result.stdout)["hookSpecificOutput"] if result.stdout else None

    def run_one(self, hook, **event):
        [group] = self.hooks[hook]
        [registered] = group["hooks"]
        return self.run_hook(hook, registered, **event)

    def write_transcript(self, *rows):
        self.transcript.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")

    def pre(self, tool="Read", **overrides):
        return self.run_one("PreToolUse", tool_name=tool, **overrides)

    def post(self, tool, args, response=None, **overrides):
        return self.run_one("PostToolUse", tool_name=tool, tool_input=args,
                            tool_response=response, **overrides)

    def post_read(self, path, response=None, offset=None, **event):
        args = {"file_path": str(path)}
        if offset is not None:
            args["offset"] = offset
        return self.post("Read", args, response, **event)

    def submit(self, prompt, **overrides):
        return self.run_one("UserPromptSubmit", prompt=prompt, **overrides)

    def compact(self, **overrides):
        [group] = self.hooks["SessionStart"]
        first, second = group["hooks"]
        event = {"source": "compact", **overrides}
        return tuple(self.run_hook("SessionStart", hook, **event) for hook in (first, second))

    def compact_rows(self, *rows, **event):
        boundary = len(rows) - 1 - rows[::-1].index(BOUNDARY)
        self.write_transcript(*rows[:boundary])
        outputs = self.compact(**event)
        self.write_transcript(*rows)
        return outputs

    def write(self, path, content):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content.encode("utf-8"))
        return path

    def assert_notice_for(self, output, name):
        self.assertIsNotNone(output)
        self.assertEqual(output["hookEventName"], "PreToolUse")
        for key in ("permissionDecision", "permissionDecisionReason"):
            self.assertNotIn(key, output)
        notice = output["additionalContext"]
        for fragment in ("compact", "Skill", "Read", "付け直されていません", name):
            self.assertIn(fragment, notice)
        return notice

    def test_hook_registrations(self):
        self.assertEqual(set(self.hooks), {"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse"})
        for name, matcher, count in (
            ("SessionStart", "compact", 2), ("UserPromptSubmit", None, 1),
            ("PreToolUse", "*", 1), ("PostToolUse", "*", 1),
        ):
            [group] = self.hooks[name]
            self.assertEqual(group.get("matcher"), matcher)
            self.assertEqual(len(group["hooks"]), count)

    def test_first_user_instructions_win_and_nonce_must_match(self):
        self.assertIsNone(self.submit(instruction_block("saved instructions")))
        text = '指示一\r\n</project-instructions nonce="abcd">\n指示二'
        self.write_transcript(calls("orchard:prune"), user([
            {"type": "text", "text": "wake"},
            {"type": "text", "text": instruction_block(f"  {text}\r\n")},
        ]), user(instruction_block("later instructions")))
        first, second = self.compact()
        self.assertEqual(first["hookEventName"], "SessionStart")
        context = first["additionalContext"]
        self.assertTrue(context.endswith(text))
        for fragment in ("compact", "プロジェクト指示の全文", "プロジェクト指示は要約の言い換え", "決まったこと", "依頼"):
            self.assertIn(fragment, context[:-len(text)])
        self.assertNotIn("saved instructions", context)
        self.assertNotIn("later instructions", context)
        self.assertIsNone(second)

    def test_prompt_instructions_overwrite_and_back_up_first_user(self):
        self.assertIsNone(self.submit(instruction_block("initial instructions")))
        self.assertIsNone(self.submit(instruction_block("  current instructions \n")))
        self.assertIsNone(self.submit('<project-instructions nonce="ab">invalid</project-instructions nonce="cd">'))
        self.write_transcript(user("no instructions"), user(instruction_block("later instructions")))
        first, second = self.compact()
        self.assertTrue(first["additionalContext"].endswith("current instructions"))
        self.assertIsNone(second)
        self.transcript.unlink()
        self.assertEqual(self.compact(), (first, second))

    def test_no_instructions_and_noncompact_session(self):
        self.write_transcript(user("no instructions"), user(instruction_block("later instructions")))
        self.assertEqual(self.compact(), (None, None))
        self.write_transcript(user(instruction_block("instructions")))
        self.assertEqual(self.compact(source="resume"), (None, None))

    def test_instructions_split_at_line_boundary_by_utf16_units(self):
        lines = [("庭🌱" * 1500) + "\r\n", "畑🍅" * 1500]
        self.write_transcript(user(instruction_block("".join(lines))))
        first, second = self.compact()
        for part, line in zip((first, second), lines):
            self.assertEqual(part["hookEventName"], "SessionStart")
            self.assertTrue(part["additionalContext"].endswith(line))
            self.assertLessEqual(len(part["additionalContext"].encode("utf-16-le")) // 2, 9000)
        self.assertNotIn(lines[1], first["additionalContext"])
        self.assertNotIn(lines[0], second["additionalContext"])
        self.assertIn("プロジェクト指示の続き", second["additionalContext"])

    def test_instructions_fallback_writes_whole_text_when_two_parts_cannot_fit(self):
        for text in ("庭\n" * 9000 + "末尾", "庭" * 9000):
            with self.subTest(lines=text.count("\n")):
                self.write_transcript(user(instruction_block(text)))
                first, second = self.compact()
                path = self.state / "session-instructions.md"
                reason = first["additionalContext"]
                self.assertIn(f"プロジェクト指示を書いたファイル {path} を Read で読み直してから続け", reason)
                self.assertNotIn("庭", reason)
                self.assertEqual(path.read_bytes().decode("utf-8"), text)
                self.assertIsNone(second)

    def test_notifies_only_missing_skill_once_until_recalled(self):
        rows = [calls("orchard:prune", "harvest"), BOUNDARY, attached("harvest")]
        self.write_transcript(*rows)
        reason = self.assert_notice_for(self.pre(), "orchard:prune")
        self.assertNotIn("harvest", reason)
        self.assertIsNone(self.pre())
        self.write_transcript(*rows, calls("prune"))
        self.assertIsNone(self.pre())

    def test_missing_skill_can_be_recovered_by_reading_its_current_file(self):
        account = self.plugins / "synced/account"
        old = self.write(account / "example/skills/prune/SKILL.md", "old skill")
        current = self.write(account / "example~g2/skills/prune/SKILL.md", "current skill")
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "example", "generation": 2}]}))
        name = "example:prune"
        self.post("Skill", {"skill": name}, {"content": f"Base directory for this skill: {old.parent}\nold skill"})
        self.compact_rows(calls(name), BOUNDARY)

        args = {"file_path": str(current)}
        self.assertIsNone(self.pre("Read", tool_input=args))
        reason = self.assert_notice_for(self.pre("Read", tool_input={**args, "limit": 1}), name)
        self.assertIn("Read", reason)
        self.assertIn(str(current), reason)
        self.assertIsNone(self.pre("Read", tool_input={"file_path": str(old)}))
        result = {"file": {"startLine": 1, "numLines": 1, "totalLines": 1, "content": "current skill"}}
        self.post("Read", args, result)
        self.assertIsNone(self.pre("Bash"))
        self.compact_rows(calls(name), BOUNDARY, calls(name), BOUNDARY)
        self.assert_notice_for(self.pre("Bash"), name)

    def test_missing_skill_never_blocks_any_tool_even_when_read_path_differs(self):
        account = self.plugins / "synced/account"
        base = self.write(account / "example/skills/prune/SKILL.md", "skill body").parent
        older = self.write(account / "example~g1/skills/prune/SKILL.md", "older generation body")
        name = "example:prune"
        self.post("Skill", {"skill": name}, {"content": f"Base directory for this skill: {base}\nskill body"})
        self.compact_rows(calls(name), BOUNDARY)

        read_older = {"file_path": str(older)}
        notices = 0
        for tool, args in (("Read", read_older), ("Bash", {"command": "ls"}),
                           ("mcp__hearthbot__no_reply_needed", {}), (REPLY, {})):
            with self.subTest(tool=tool):
                output = self.pre(tool, tool_input=args)
                for key in ("permissionDecision", "permissionDecisionReason"):
                    self.assertNotIn(key, output or {})
                notices += name in (output or {}).get("additionalContext", "")
        self.assertEqual(notices, 1)

    def test_missing_skill_can_be_recovered_by_a_whole_cat(self):
        path = self.write(self.plugins / "example/skills/prune/SKILL.md", "skill body")
        name = "example:prune"
        self.post("Skill", {"skill": name}, {"content": f"Base directory for this skill: {path.parent}\nskill body"})
        self.compact_rows(calls(name), BOUNDARY)

        args = {"command": f"cat {shlex.quote(str(path))}"}
        self.assertIsNone(self.pre("Bash", tool_input=args))
        self.post("Bash", args, {"stdout": "skill body", "stdoutTruncated": True})
        self.assert_notice_for(self.pre("Read"), name)
        self.post("Bash", args, {"stdout": "skill body"})
        self.assertIsNone(self.pre("Read"))

    def test_malformed_transcript_row_does_not_require_reattached_skill(self):
        self.post("Skill", {"skill": "orchard:prune"})
        self.compact()
        self.assert_notice_for(self.pre(), "orchard:prune")
        self.write_transcript(calls("orchard:prune"), BOUNDARY, attached("orchard:prune"))
        with self.transcript.open("a", encoding="utf-8") as transcript:
            transcript.write('{"type": "attachment", "attachment":')
        self.assertIsNone(self.pre())

    def test_uses_latest_compact_boundary(self):
        rows = [calls("orchard:prune"), BOUNDARY, attached("orchard:prune"),
                calls("orchard:graft", "harvest"), BOUNDARY, attached("harvest")]
        self.write_transcript(*rows)
        reason = self.assert_notice_for(self.pre(), "orchard:prune")
        self.assertIn("orchard:graft", reason)
        self.assertNotIn("harvest", reason)
        self.write_transcript(calls("orchard:prune"))
        self.assertIsNone(self.pre())

    def test_matches_qualified_skill_names_and_their_short_names(self):
        self.write_transcript(calls("garden:orchard:prune"), BOUNDARY, attached("prune"))
        self.assertIsNone(self.pre())
        self.write_transcript(calls("prune"), BOUNDARY, attached("orchard:prune"))
        self.assertIsNone(self.pre())
        self.write_transcript(calls("a:review", "b:review", "review"), BOUNDARY, attached("b:review"))
        reason = self.assert_notice_for(self.pre(), "a:review")
        self.assertNotIn("b:review", reason)

    def test_notice_is_skipped_for_skill_and_tool_search_and_never_denies(self):
        self.write_transcript(calls("orchard:prune"), BOUNDARY)
        for tool in ("Skill", "ToolSearch"):
            with self.subTest(tool=tool):
                self.assertIsNone(self.pre(tool))
        self.assert_notice_for(self.pre(POST_MESSAGE), "orchard:prune")
        self.assertIsNone(self.pre(POST_WIDGET))

    def test_missing_or_unreadable_transcript_uses_recorded_skill_calls(self):
        self.assertIsNone(self.post("Skill", {"skill": "orchard:prune"}, {"commandName": "prune"}))
        self.assertIsNone(self.post("Skill", {"skill": "orchard:graft"}))
        self.assertIsNone(self.pre())
        self.compact()
        self.assertIn("orchard:graft", self.assert_notice_for(self.pre(), "orchard:prune"))
        self.assertIsNone(self.pre(POST_MESSAGE))
        self.post("Skill", {"skill": "prune"})
        self.transcript.write_bytes(b"\xff")
        self.assertNotIn("prune", self.assert_notice_for(self.pre(), "orchard:graft"))
        self.post("Skill", {"skill": "graft"})
        self.assertIsNone(self.pre())
        self.compact()
        self.assertIn("orchard:graft", self.assert_notice_for(self.pre(), "orchard:prune"))

    def test_obsolete_configuration_is_ignored(self):
        config = {"instructions": str(self.home / "obsolete.md"), "skills": []}
        self.write(self.home / ".claude/instruction-refresh.json", json.dumps(config))
        self.write(self.home / "obsolete.md", "obsolete instructions")
        self.env.update(INSTRUCTION_REFRESH_INSTRUCTIONS=config["instructions"],
                        INSTRUCTION_REFRESH_CONFIG=str(self.home / ".claude/instruction-refresh.json"),
                        INSTRUCTION_REFRESH_SKILLS="unrelated:*")
        self.assertEqual(self.compact_rows(calls("prune"), BOUNDARY), (None, None))
        self.assert_notice_for(self.pre(), "prune")

    def test_only_eligible_whole_markdown_returns_with_current_text(self):
        installed = self.write(self.plugins / "plugin/guide.md", "previous guide")
        base = self.home / "checkout/skill"
        external = self.write(base / "references/note.md", "previous note")
        skill = self.write(base / "SKILL.md", "Skill-only body")
        outside = self.write(base.parent / "note.md", "excluded outside body")
        partial = self.write(self.plugins / "plugin/partial.md", "excluded offset body")
        truncated = self.write(self.plugins / "plugin/truncated.md", "excluded truncated body")
        link = self.plugins / "plugin/alias.md"
        link.symlink_to(outside)

        self.assertIsNone(self.post("Skill", {"skill": "a:skill"}, {
            "content": [{"type": "text", "text": f"Base directory for this skill: {base}\nSkill-only body"}],
        }))
        for path in (installed, external, outside, link):
            self.assertIsNone(self.post_read(path))
        self.post_read(partial, {"file": {"startLine": 1, "numLines": 1, "totalLines": 1}}, offset=1)
        self.post_read(truncated, {"file": {"startLine": 1, "numLines": 1, "totalLines": 2}})
        self.write(installed, "current guide")
        self.write(external, "current note")
        self.write_transcript(calls("a:skill"))
        self.assertIsNone(self.pre())
        self.compact()
        self.write_transcript(calls("a:skill"), BOUNDARY, attached("a:skill"))

        output = self.pre()
        self.assertNotIn("permissionDecision", output)
        context = output["additionalContext"]
        for path, body in ((installed, "current guide"), (external, "current note")):
            self.assertIn(f"（1/1、{path}）", context)
            self.assertIn(body, context)
        for omitted in ("excluded", "previous", str(link), str(skill), "Skill-only body"):
            self.assertNotIn(omitted, context)
        self.assertIsNone(self.pre())

    def test_read_skill_markdown_returns_after_compact(self):
        path = self.write(self.plugins / "example/SKILL.md", "previous skill text")
        self.assertIsNone(self.post_read(path))
        self.compact()
        self.write(path, "current skill text")

        context = self.pre()["additionalContext"]
        self.assertIn(f"（1/1、{path}）", context)
        self.assertIn("current skill text", context)
        self.assertNotIn("previous skill text", context)
        self.assertIsNone(self.pre())

    def test_read_skill_markdown_skips_only_matching_reattached_base(self):
        base = self.plugins / "example"
        earlier = self.write(self.plugins / "earlier/SKILL.md", "earlier skill text")
        body = f"reattached skill text\nBase directory for this skill: {earlier.parent}"
        reattached = self.write(base / "SKILL.md", body)
        for path in (reattached, earlier):
            self.post_read(path)
        self.compact()
        self.write_transcript(
            BOUNDARY,
            attachment("invoked_skills", skills=[{
                "name": "earlier", "content": f"Base directory for this skill: {earlier.parent}\nEarlier",
            }]),
            BOUNDARY,
            attachment("invoked_skills", skills=[{
                "name": "example",
                "content": f"Base directory for this skill: {base}\n{body}",
            }]),
        )

        context = self.pre()["additionalContext"]
        self.assertIn("earlier skill text", context)
        self.assertNotIn(str(reattached), context)
        self.assertNotIn("reattached skill text", context)
        self.assertIsNone(self.pre())

    def test_skill_base_can_come_from_transcript_tool_result_or_meta(self):
        first = self.write(self.home / "first/external.md", "tool result note")
        second = self.write(self.home / "second/external.md", "meta text note")
        call = calls("first")
        call["message"]["content"][0]["id"] = "skill-call"
        self.write_transcript(call, user([{
            "type": "tool_result", "tool_use_id": "skill-call",
            "content": f"Base directory for this skill: {first.parent}\nInstructions",
        }]), user(f"Base directory for this skill: {second.parent}\nInstructions", isMeta=True))
        self.post_read(first)
        self.post_read(second)
        self.compact()
        self.transcript.unlink()
        context = self.pre()["additionalContext"]
        self.assertIn("tool result note", context)
        self.assertIn("meta text note", context)

    def test_only_full_file_attachments_after_latest_boundary_and_rereads_skip_injection(self):
        full = self.write(self.plugins / "full.md", "attached text")
        reference = self.write(self.plugins / "reference.md", "referenced text")
        earlier = self.write(self.plugins / "earlier.md", "previous boundary text")
        reread = self.write(self.plugins / "reread.md", "reread text")
        for path in (full, reference, earlier, reread):
            self.post_read(path)
        self.compact()
        self.write_transcript(BOUNDARY, attachment("file", filename=str(earlier)), BOUNDARY,
                              attachment("file", filename=str(full), content={"file": {
                                  "startLine": 1, "numLines": 1, "totalLines": 1, "content": "attached text",
                              }}),
                              attachment("compact_file_reference", filename=str(reference)))
        self.post_read(reread)
        context = self.pre()["additionalContext"]
        self.assertIn("referenced text", context)
        self.assertIn("previous boundary text", context)
        self.assertNotIn("attached text", context)
        self.assertNotIn("reread text", context)
        self.assertIsNone(self.pre())

    def test_whole_read_defers_only_its_pending_markdown_until_post_tool_use(self):
        account = self.plugins / "synced/account"
        old = self.write(account / "example/guide.md", "old guide")
        current = self.write(account / "example~g2/guide.md", "current guide")
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "example", "generation": 2}]}))
        other = self.write(self.plugins / "other.md", "other pending text")
        for path in (old, other):
            self.post_read(path)
        self.compact()

        args = {"file_path": str(current.relative_to(self.home))}
        context = self.pre("Read", tool_input=args)["additionalContext"]
        self.assertIn("other pending text", context)
        self.assertNotIn("current guide", context)
        state_path = self.state / "session.json"
        record = json.loads(state_path.read_text(encoding="utf-8"))["compact"]
        self.assertEqual(record["pending"], [str(current)])

        self.post("Read", args, {"file": {
            "startLine": 1, "numLines": 1, "totalLines": 1, "content": "current guide",
        }})
        record = json.loads(state_path.read_text(encoding="utf-8"))["compact"]
        self.assertEqual(record["pending"], [])
        self.assertEqual(record["delivered"][str(current)], hashlib.sha256(current.read_bytes()).hexdigest())
        self.assertIsNone(self.pre("Bash"))

    def test_read_with_limit_or_offset_injects_its_pending_markdown(self):
        path = self.write(self.plugins / "guide.md", "first line\nsecond line")
        for option in ("limit", "offset"):
            with self.subTest(option=option):
                self.post_read(path)
                self.compact()
                context = self.pre("Read", tool_input={"file_path": str(path), option: 1})["additionalContext"]
                self.assertIn("first line\nsecond line", context)

    def test_bash_counts_full_output_and_named_duplicates(self):
        original = "whole Markdown line from Bash\n" * 14
        direct = self.write(self.plugins / "direct file.md", "already changed on disk")
        indirect = self.write(self.plugins / "indirect.md", original)
        self.write(self.plugins / "twin.md", original)
        self.post("Bash", {"command": f"cat -- {shlex.quote(str(direct))}"}, {"stdout": original})
        self.post("Bash", {"command": "printf output"}, {"stdout": original})
        self.post("Bash", {"command": f'for f in {shlex.quote(str(indirect))}; do cat "$f"; done'},
                  {"stdout": "before\n" + original.rstrip("\n") + "\nafter\n"})
        self.compact()
        self.write(indirect, "latest indirect Markdown")
        context = self.pre()["additionalContext"]
        self.assertIn("already changed on disk", context)
        self.assertIn("latest indirect Markdown", context)
        self.assertNotIn("twin.md", context)
        self.assertIsNone(self.pre())

    def test_bash_ignores_partial_and_truncated_output(self):
        original = ("a long Markdown line " * 4 + "\n") * 10
        path = self.write(self.plugins / "guide.md", original)
        command = f"cat {shlex.quote(str(path))}"
        self.post("Bash", {"command": command}, {"stdout": original, "stdoutTruncated": True})
        self.post("Bash", {"command": f"head -5 {shlex.quote(str(path))}"},
                  {"stdout": "".join(original.splitlines(keepends=True)[:5])})
        self.post("Bash", {"command": "printf output"}, {"stdout": "prefix " + original})
        self.compact()
        self.assertIsNone(self.pre())

    def test_long_markdown_is_delivered_across_calls_without_stopping_any_tool(self):
        text = "📝" * 10000 + "\nlast line"
        path = self.write(self.plugins / "long.md", text)
        self.post_read(path)
        self.compact()
        pieces = []
        for index, tool in enumerate((REPLY, POST_MESSAGE, POST_WIDGET), 1):
            output = self.pre(tool)
            self.assertEqual(output["hookEventName"], "PreToolUse")
            self.assertNotIn("permissionDecision", output)
            self.assertNotIn("permissionDecisionReason", output)
            context = output["additionalContext"]
            self.assertLessEqual(len(context.encode("utf-16-le")) // 2, 9000)
            self.assertIn(f"（{index}/3、{path}）", context)
            pieces.append(context.split("\n\n", 1)[1])
        self.assertEqual("".join(pieces), text)
        self.assertIsNone(self.pre(REPLY))

    def test_live_update_injects_changed_whole_read_once(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/another-account"
        relative = "skills/guide/SKILL.md"
        old = self.write(account / "handbook" / relative, "first edition")
        self.post_read(old)
        new = self.write(account / "handbook~g2" / relative, "second edition: $ARGUMENTS")
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "handbook", "version": "2.0", "generation": 2}]}))
        context = self.submit("continue")["additionalContext"]
        for fragment in ("handbook", "2.0", str(new), "second edition: $ARGUMENTS"):
            self.assertIn(fragment, context)
        self.assertIsNone(self.pre())
        self.assertIsNone(self.post("Glob", {}))

    def test_live_update_skips_unchanged_and_partial_reads(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/account"
        for name in ("same", "partial", "unread"):
            path = self.write(account / "garden" / (name + ".md"), "old")
            if name == "same":
                self.post_read(path)
            if name == "partial":
                self.post_read(path, {"file": {"startLine": 1, "numLines": 1, "totalLines": 2}})
            self.write(account / "garden~g2" / path.name, "old" if name == "same" else "new")
        self.write(account / "manifest.json", '{"plugins":[{"name":"garden","generation":2}]}')
        self.assertIsNone(self.pre())
        self.assertIsNone(self.submit("continue"))

    def test_live_update_recovers_whole_read_from_transcript(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/account"
        old = account / "atlas/guide.md"
        self.write_transcript({"type": "assistant", "message": {"content": [
            {"type": "tool_use", "name": "Read", "id": "r", "input": {"file_path": str(old)}}]}},
            user([{"type": "tool_result", "tool_use_id": "r", "content": "before"}],
                 toolUseResult={"file": {"startLine": 1, "numLines": 1, "totalLines": 1, "content": "before"}}))
        self.write(account / "atlas~g2/guide.md", "after")
        self.write(account / "manifest.json", '{"plugins":[{"name":"atlas","generation":2}]}')
        self.assertTrue(self.post("Glob", {})["additionalContext"].endswith("after"))
        self.assertIsNone(self.pre())

    def test_live_bash_read_delivers_whole_update_across_hooks(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/work"
        old = self.write(account / "garden/guide.md", "first edition\n")
        self.write(account / "manifest.json", '{"plugins":[{"name":"garden"}]}')
        self.assertIsNone(self.post("Bash", {"command": f"cat {shlex.quote(str(old))}"},
                                    {"stdout": "first edition"}))
        body = "新しい版🌱\n" * 1000
        self.write(account / "garden~g2/guide.md", body)
        self.write(account / "manifest.json", '{"plugins":[{"name":"garden","generation":2}]}')
        parts = []
        for _ in range(10):
            output = self.pre()
            if output is None:
                break
            parts.append(output["additionalContext"].split("\n\n", 1)[1])
        self.assertGreater(len(parts), 1)
        self.assertEqual("".join(parts), body)
        self.assertIsNone(self.submit("continue"))

    def test_live_project_instructions_follow_source_revision(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        self.env["PROJECTS_CORE_DIR"] = str(self.home / "core")
        self.write_transcript(user(instruction_block("old\n原文: example-org/settings@abcdef1")))
        new = "new instructions\n原文: example-org/settings@abcdef2（AGENTS.md）"
        self.write(self.home / "core/current.md", new)
        self.assertTrue(self.pre()["additionalContext"].endswith(new))
        self.assertIsNone(self.pre())

    def test_synced_markdown_uses_current_manifest_generation_after_compact(self):
        account = self.plugins / "synced/account"
        old = self.write(account / "example/references/guide.md", "old generation text")
        self.post_read(old)
        current = self.write(account / "example~g2/references/guide.md", "new generation text")
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "example", "generation": 2}]}))
        self.compact()

        context = self.pre()["additionalContext"]
        self.assertIn(str(current), context)
        self.assertIn("new generation text", context)
        self.assertNotIn("old generation text", context)
        self.assertIsNone(self.pre())

    def test_synced_markdown_reread_in_another_generation_skips_injection(self):
        account = self.plugins / "synced/account"
        old = self.write(account / "example/references/guide.md", "old generation text")
        self.post_read(old)
        current = self.write(account / "example~g2/references/guide.md", "new generation text")
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "example", "generation": 2}]}))
        self.compact()
        self.post_read(current)

        self.assertIsNone(self.pre())

    def test_unreadable_markdown_does_not_stop_reply(self):
        path = self.write(self.plugins / "deleted.md", "old Markdown")
        self.post_read(path)
        self.compact()
        path.unlink()
        self.assertIsNone(self.pre(REPLY))

    def test_markdown_changed_during_injection_restarts_with_current_text(self):
        path = self.write(self.plugins / "changed.md", "前" * 10000)
        self.post_read(path)
        self.compact()
        self.assertIn(f"（1/2、{path}）", self.pre()["additionalContext"])
        current = "今" * 10000
        self.write(path, current)
        pieces = []
        for index in (1, 2):
            context = self.pre()["additionalContext"]
            self.assertIn(f"（{index}/2、{path}）", context)
            pieces.append(context.split("\n\n", 1)[1])
        self.assertEqual("".join(pieces), current)
        self.assertIsNone(self.pre())

    def test_unreadable_state_does_not_stop_tools_without_a_transcript(self):
        self.write(self.state / "session.json", "{")
        self.assertEqual(self.compact(), (None, None))
        self.assertIsNone(self.pre(REPLY))

    def test_subagent_hooks_neither_record_nor_restore(self):
        self.write_transcript(user(instruction_block("instructions")), calls("prune"))
        path = self.write(self.plugins / "subagent.md", "subagent note")
        self.assertEqual(self.compact(agent_id="a"), (None, None))
        self.assertIsNone(self.submit(instruction_block("subagent instructions"), agent_id="a"))
        self.assertIsNone(self.post_read(path, agent_id="a"))
        self.assertIsNone(self.post("Skill", {"skill": "worker"}, agent_id="a"))
        self.assertIsNone(self.pre(agent_id="a"))
        self.transcript.unlink()
        self.assertEqual(self.compact(), (None, None))
        self.assertIsNone(self.pre())

    def test_compact_restores_current_registered_instructions(self):
        v1 = "V1 rules"
        v2 = ("FIRST_HALF\n" + "行\n" * 179
              + "SECOND_HALF\n原文: u-ichi/claude-projects-config@abcdef0\n")
        path = self.write(self.home / "current.md", v1)
        sources = json.dumps({"instructions": {"path": str(path)}})
        self.write(self.state / "session.sources.json", sources)
        self.write(path, v2)
        self.write_transcript(user(instruction_block(v1)))
        configured = "".join((out or {}).get("additionalContext", "") for out in self.compact())

        del self.env["INSTRUCTION_REFRESH_STATE_DIR"]
        self.env["TMPDIR"] = str(self.home)
        self.write(self.home / "instruction-refresh/session.sources.json", sources)
        default = "".join((out or {}).get("additionalContext", "") for out in self.compact())

        for context in (configured, default):
            self.assertEqual(context.count(v2), 1)
            self.assertNotIn(v1, context)

    def test_compact_record_tracks_pending_and_delivered_markdown(self):
        account = self.plugins / "synced/acc"
        old = self.write(account / "orchard/guide.md", "old guide")
        current = self.write(account / "orchard~g2/guide.md", "current g2 guide")
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "orchard", "generation": 2}]}))
        instructions = self.write(self.home / "current.md", "registered instructions")
        sources = self.write(self.state / "session.sources.json",
                             json.dumps({"instructions": {"path": str(instructions)}}))
        self.post_read(old)
        self.write_transcript(user(instruction_block("first-row instructions")))
        [group] = self.hooks["SessionStart"]
        first_hook = group["hooks"][0]
        state_path = self.state / "session.json"

        self.run_hook("SessionStart", first_hook, source="compact")
        self.write_transcript(user(instruction_block("first-row instructions")), BOUNDARY)
        before = json.loads(state_path.read_text(encoding="utf-8")).get("compact")
        output = self.pre("Bash")
        after = json.loads(state_path.read_text(encoding="utf-8")).get("compact")
        sources.unlink()
        self.run_hook("SessionStart", first_hook, source="compact")
        self.write_transcript(user(instruction_block("first-row instructions")), BOUNDARY, BOUNDARY)
        second = json.loads(state_path.read_text(encoding="utf-8")).get("compact")

        self.assertIsInstance(before, dict)
        self.assertIsInstance(before["epoch"], str)
        self.assertEqual(before["instructions"], {
            "path": str(instructions),
            "sha256": hashlib.sha256(instructions.read_bytes()).hexdigest(),
        })
        self.assertEqual(before["pending"], [str(current)])
        self.assertIsInstance(before["delivered"], dict)
        self.assertIsNone(before["delivered"].get(str(current)))
        self.assertIn("current g2 guide", (output or {}).get("additionalContext", ""))
        self.assertEqual(after["epoch"], before["epoch"])
        self.assertEqual(after["pending"], [])
        self.assertEqual(after["delivered"][str(current)], hashlib.sha256(current.read_bytes()).hexdigest())
        self.assertIsInstance(second["epoch"], str)
        self.assertNotEqual(second["epoch"], before["epoch"])
        self.assertEqual(second["instructions"], {
            "path": None,
            "sha256": hashlib.sha256(b"first-row instructions").hexdigest(),
        })

    def test_partial_and_stale_file_attachments_are_restored(self):
        account = self.plugins / "synced/acc"
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "orchard", "generation": 1}]}))
        partial = self.write(account / "orchard/long.md", "line1\nline2\nline3\n")
        stale = self.write(account / "orchard/stale.md", "new body\n")
        current = self.write(account / "orchard/current.md", "already current\n")
        rows = [BOUNDARY]
        for path, attached_text, count, total in (
            (partial, "line1\n", 1, 3),
            (stale, "old body\n", 1, 1),
            (current, "already current\n", 1, 1),
        ):
            whole_file = {"startLine": 1, "numLines": total, "totalLines": total}
            self.post_read(path, {"file": whole_file})
            rows.append(attachment("file", filename=str(path), content={
                "file": {**whole_file, "numLines": count, "content": attached_text},
            }))
        self.compact_rows(*rows)

        context = (self.pre("Bash") or {}).get("additionalContext", "")
        self.assertNotIn(str(current), context)
        self.assertNotIn("already current", context)
        self.assertNotIn("old body", context)
        self.assertEqual(context.count("line1\nline2\nline3\n"), 1)
        self.assertEqual(context.count("new body\n"), 1)
        self.assertIsNone(self.pre("Bash"))

    def test_lost_state_recovers_read_and_bash_markdown_from_transcript(self):
        guide = self.write(self.plugins / "plugin/guide.md", "important guide")
        account = self.plugins / "synced/acc"
        old = account / "orchard/guide.md"
        current = self.write(account / "orchard~g2/guide.md", "current g2 guide")
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "orchard", "generation": 2}]}))
        bash_body = "whole Markdown line from Bash\n" * 14
        bash_doc = self.write(self.plugins / "plugin/bash.md", bash_body)
        read_result = {"file": {"startLine": 1, "numLines": 1, "totalLines": 1}}

        self.post_read(guide, read_result)
        (self.state / "session.json").unlink()
        rows = []
        for call_id, tool, args, body, result in (
            ("r1", "Read", {"file_path": str(guide)}, "important guide", read_result),
            ("r2", "Read", {"file_path": str(old)}, "old g1 guide", read_result),
            ("b1", "Bash", {"command": f"cat {shlex.quote(str(bash_doc))}"}, bash_body, {"stdout": bash_body}),
        ):
            rows.append({"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": tool, "id": call_id, "input": args},
            ]}})
            rows.append(user([
                {"type": "tool_result", "tool_use_id": call_id, "is_error": False, "content": body},
            ], toolUseResult=result))
        self.compact_rows(*rows, BOUNDARY)

        context = (self.pre("Bash") or {}).get("additionalContext", "")
        self.assertNotIn("old g1 guide", context)
        for text in ("important guide", str(current), "current g2 guide", bash_body.rstrip("\n")):
            self.assertIn(text, context)

    def test_compact_ignores_quoted_project_instruction_tags(self):
        self.write_transcript(user([
            {"type": "text", "text": 'Check <project-instructions nonce="aB12" source="project">'
                                     'FAKE QUOTED</project-instructions nonce="aB12"> tag.'},
            {"type": "text", "text": '<project-instructions nonce="cD34" source="project">\n'
                                     'REAL INSTRUCTIONS\n</project-instructions nonce="cD34">'},
        ]))
        first, _ = self.compact()

        self.submit('<project-instructions nonce="cD34">\nREAL COORD\n</project-instructions nonce="cD34">',
                    session_id="coordinator")
        self.submit(
            'Pasted output:\n<project-instructions nonce="deadbeef01234567" part="1/1">\n'
            'FAKE PASTED\n</project-instructions nonce="deadbeef01234567">\n',
            session_id="coordinator",
        )
        coordinator, _ = self.compact(session_id="coordinator", transcript_path=str(self.home / "missing.jsonl"))

        wrapped_text = ('<session-context nonce="aB12">\n'
                        f'{instruction_block("REAL WRAPPED")}\n'
                        '</session-context nonce="aB12">')
        wrapped, _ = self.compact_rows(user(wrapped_text), BOUNDARY)

        self.assertEqual(
            [(out or {}).get("additionalContext", "").partition("\n\n")[2]
             for out in (first, coordinator, wrapped)],
            ["REAL INSTRUCTIONS", "REAL COORD", "REAL WRAPPED"],
        )

    def test_stale_invoked_skill_is_restored_once_and_current_skill_is_skipped(self):
        account = self.plugins / "synced/acc"
        plugin = account / "project-rules"
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "project-rules", "generation": 1}]}))
        rows = []
        skills = []
        for skill, body in (("alpha", "# alpha\nold body"), ("beta", "# beta\nsame body")):
            name = f"project-rules:{skill}"
            base = plugin / "skills" / skill
            self.write(base / "SKILL.md", f"---\nname: {skill}\n---\n{body}\n")
            rendered = f"Base directory for this skill: {base}\n\n{body}\n"
            if skill == "beta":
                rendered += "\nARGUMENTS: orchard\n"
            call = calls(name)
            call["message"]["content"][0]["id"] = f"sk-{skill}"
            rows.append(call)
            self.post("Skill", {"skill": name}, {"success": True, "commandName": name, "content": rendered})
            skills.append({"name": name, "content": rendered})
        current = "# alpha\nNEW BODY"
        self.write(plugin / "skills/alpha/SKILL.md", f"---\nname: alpha\n---\n{current}\n")
        rows.extend((BOUNDARY, attachment("invoked_skills", skills=skills)))
        compact_contexts = self.compact_rows(*rows)
        first = self.pre("Bash")
        if first and first.get("additionalContext"):
            rows.append(attachment("hook_additional_context", content=[first["additionalContext"]]))
            self.write_transcript(*rows)
        later = self.pre("Bash")

        context = (first or {}).get("additionalContext", "")
        self.assertIn("project-rules:alpha", context)
        self.assertIn("Skill", context)
        self.assertIn(str(plugin / "skills/alpha/SKILL.md"), context)
        self.assertEqual(len(context.splitlines()), 1)
        self.assertIsNone(later)
        contexts = "\n".join((out or {}).get("additionalContext", "") for out in (*compact_contexts, first))
        for omitted in ("NEW BODY", "old body", "name: alpha", "same body", str(plugin / "skills/beta/SKILL.md")):
            self.assertNotIn(omitted, contexts)

    def test_skill_placeholders_are_not_injected_raw(self):
        account = self.plugins / "synced/acc"
        base = account / "orchard/skills/deploy"
        path = self.write(base / "SKILL.md",
                          "---\nname: deploy\ndescription: Deploy app\n---\n"
                          "Run ${CLAUDE_SKILL_DIR}/run.sh $ARGUMENTS\n")
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "orchard", "generation": 1}]}))
        name = "orchard:deploy"
        self.write_transcript()
        invoked = self.pre("Skill", tool_input={"skill": name, "args": "prod"})
        call = calls(name)
        call["message"]["content"][0].update(id="sk1", input={"skill": name, "args": "prod"})
        compact = self.compact_rows(call, BOUNDARY, attachment("invoked_skills", skills=[{
            "name": name, "content": f"Base directory for this skill: {base}\n\nRun {base}/run.sh prod\n",
        }]))
        reattached = self.pre("Bash")

        read = self.post_read(path)
        compact_without_attachment = self.compact_rows(call, BOUNDARY, BOUNDARY)
        unreattached = self.pre("Bash")
        for output in (invoked, *compact, reattached, read, *compact_without_attachment, unreattached):
            self.assertNotIn("$ARGUMENTS", json.dumps(output))
            notice = (output or {}).get("additionalContext", "")
            if notice:
                paragraphs = notice.split("\n\n")
                for paragraph in paragraphs:
                    self.assertEqual(len(paragraph.splitlines()), 1)
                self.assertIn(path.name, paragraphs[0])

    def test_review_registered_source_is_not_reinjected_as_markdown(self):
        text = "current project rules\n"
        path = self.write(self.plugins / "plugin/instructions.md", text)
        self.post_read(path)
        self.write(self.state / "session.sources.json", json.dumps({"instructions": {"path": str(path)}}))
        first, second = self.compact()
        self.assertEqual(first["additionalContext"].count(text), 1)
        self.assertIsNone(second)
        record = json.loads((self.state / "session.json").read_text())["compact"]
        self.assertNotIn(str(path), record["pending"])
        self.assertIsNone(self.pre("Bash"))

    def test_review_read_of_old_generation_does_not_defer_or_settle_current(self):
        account = self.plugins / "synced/account"
        old = self.write(account / "example/guide.md", "old guide")
        current = self.write(account / "example~g2/guide.md", "current guide")
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "example", "generation": 2}]}))
        self.post_read(old)
        self.compact()

        output = self.pre("Read", tool_input={"file_path": str(old)})
        self.assertIn("current guide", (output or {}).get("additionalContext", ""))
        self.post_read(old)
        record = json.loads((self.state / "session.json").read_text())["compact"]
        self.assertEqual(record["delivered"][str(current)], hashlib.sha256(current.read_bytes()).hexdigest())

        self.post_read(current)
        self.compact()
        self.post_read(old)
        record = json.loads((self.state / "session.json").read_text())["compact"]
        self.assertEqual(record["pending"], [str(current)])
        self.assertIn("current guide", self.pre("Bash")["additionalContext"])
        self.assertIsNone(self.pre("Bash"))

    def test_review_meta_base_does_not_take_over_read_skill_markdown(self):
        path = self.write(self.home / "checkout/skill/SKILL.md", "skill read as Markdown")
        self.write_transcript(user(f"Base directory for this skill: {path.parent}\nPrior body", isMeta=True))
        self.post_read(path)
        self.compact_rows(user(f"Base directory for this skill: {path.parent}\nPrior body", isMeta=True), BOUNDARY)

        output = self.pre("Bash")
        self.assertIn("skill read as Markdown", (output or {}).get("additionalContext", ""))
        self.assertIsNone(self.pre("Bash"))

    def test_review_truncated_skill_gets_only_the_current_remainder(self):
        prefix = "# Already attached\nKnown body"
        tail = "\n" + "残り" * 3000 + "\n" + "終わり" * 1700
        path = self.write(self.plugins / "skill/SKILL.md", f"---\nname: example\n---\n{prefix}{tail}\n")
        self.compact_rows(calls("example"), BOUNDARY, attachment("invoked_skills", skills=[{
            "name": "example",
            "content": f"Base directory for this skill: {path.parent}\n\n{prefix}\n\n[... skill content truncated for compaction]",
        }]))

        state_path = self.state / "session.json"
        parts = []
        for index in (1, 2):
            output = self.pre("Bash")
            context = (output or {}).get("additionalContext", "")
            self.assertNotIn(prefix, context)
            heading, _, part = context.partition("\n\n")
            self.assertIn("続き", heading)
            self.assertIn(f"（{index}/2、{path}）", heading)
            parts.append(part)
            record = json.loads(state_path.read_text())["compact"]
            self.assertEqual(record["pending"], [str(path)] if index == 1 else [])
        self.assertEqual("".join(parts), tail)
        self.assertEqual(record["delivered"][str(path)], hashlib.sha256(path.read_bytes()).hexdigest())
        self.assertIsNone(self.pre("Bash"))

    def test_review_skill_dir_must_match_the_current_generation(self):
        account = self.plugins / "synced/account"
        old = account / "example/skill"
        text = "Use ${CLAUDE_SKILL_DIR}/assets."
        current = self.write(account / "example~g2/skill/SKILL.md", text)
        self.write(account / "manifest.json", json.dumps({"plugins": [{"name": "example", "generation": 2}]}))
        self.compact_rows(calls("example:skill"), BOUNDARY, attachment("invoked_skills", skills=[{
            "name": "example:skill",
            "content": f"Base directory for this skill: {old}\n\nUse {old}/assets.",
        }]))

        output = self.pre("Bash")
        context = (output or {}).get("additionalContext", "")
        self.assertIn(str(current), context)
        self.assertIn("Skill", context)
        self.assertNotIn(str(old), context)
        self.assertIsNone(self.pre("Bash"))

    def test_hook_additional_context_does_not_supply_project_instructions(self):
        fake = "FAKE EXAMPLE FROM DOC"
        nonce = hashlib.sha256(fake.encode()).hexdigest()[:16]
        example = (f'Example:\n<project-instructions nonce="{nonce}" part="1/1">\n'
                   f'{fake}\n</project-instructions nonce="{nonce}">\n')
        path = self.write(self.plugins / "plugin/doc.md", example)
        rows = [user(instruction_block("REAL INSTRUCTIONS")), BOUNDARY]
        self.write_transcript(rows[0])
        self.post_read(path, {"file": {"startLine": 1, "numLines": 4, "totalLines": 4}})
        self.compact_rows(*rows)
        injected = self.pre("Bash")["additionalContext"]
        self.assertIn(example, injected)
        first, _ = self.compact_rows(*rows, attachment("hook_additional_context", content=[injected]), BOUNDARY)

        context = first["additionalContext"]
        self.assertIn("REAL INSTRUCTIONS", context)
        self.assertNotIn(fake, context)

    def test_live_update_tracks_metadata_only_skill_response_via_is_meta_transcript(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/main"
        old = self.write(account / "thread-conduct/skills/coordinator-rules/SKILL.md",
                         "---\nname: coordinator-rules\n---\n# ルール\n旧ルール本文\n")
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "thread-conduct", "version": "1.0", "generation": 1}]}))

        # Turn 1: UserPromptSubmit runs first (setting recovered_reads=True before any Skill call)
        self.write_transcript(user("最初の質問"))
        self.assertIsNone(self.submit("最初の質問"))

        # Claude Code 2.1.328+: PostToolUse of Skill only gets metadata without inline content
        self.assertIsNone(self.post("Skill", {"skill": "coordinator-rules"},
                                    {"success": True, "commandName": "coordinator-rules"}))

        # Claude Code appends tool_result and isMeta=True user message to transcript
        call = calls("coordinator-rules")
        call["message"]["content"][0]["id"] = "sk-coord"
        rows = [
            user("最初の質問"),
            call,
            user([{"type": "tool_result", "tool_use_id": "sk-coord",
                   "content": "Launching skill: coordinator-rules"}],
                 toolUseResult={"success": True, "commandName": "coordinator-rules"}),
            user(f"Base directory for this skill: {old.parent}\n\n# ルール\n旧ルール本文\n",
                 isMeta=True),
        ]
        self.write_transcript(*rows)

        # Same generation: must not inject duplicate copy
        self.assertIsNone(self.pre("Bash"))

        # Generation 2 synced to disk
        new = self.write(account / "thread-conduct~g2/skills/coordinator-rules/SKILL.md",
                         "---\nname: coordinator-rules\n---\n# ルール\n更新後ルール本文\n")
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "thread-conduct", "version": "2.0", "generation": 2}]}))

        out = self.submit("次の質問")
        self.assertIsNotNone(out)
        context = out["additionalContext"]
        self.assertIn(str(new), context)
        self.assertIn("coordinator-rules", context)
        self.assertIn("Skill", context)
        self.assertNotIn("更新後ルール本文", context)
        self.assertIsNone(self.pre("Bash"))
        self.assertIsNone(self.submit("さらに次の質問"))

    def test_live_update_skips_injection_when_skill_recalled_on_new_generation(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/main"
        old = self.write(account / "thread-conduct/skills/coordinator-rules/SKILL.md",
                         "---\nname: coordinator-rules\n---\n# ルール\n第1世代\n")
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "thread-conduct", "version": "1.0", "generation": 1}]}))
        call1 = calls("coordinator-rules")
        call1["message"]["content"][0]["id"] = "sk1"
        rows = [
            call1,
            user(f"Base directory for this skill: {old.parent}\n\n# ルール\n第1世代\n", isMeta=True),
        ]
        self.write_transcript(*rows)
        self.assertIsNone(self.pre("Bash"))

        # Generation 2 arrives, and Claude calls Skill("coordinator-rules") directly
        new = self.write(account / "thread-conduct~g2/skills/coordinator-rules/SKILL.md",
                         "---\nname: coordinator-rules\n---\n# ルール\n第2世代\n")
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "thread-conduct", "version": "2.0", "generation": 2}]}))

        # PreToolUse of Skill("coordinator-rules") must defer rather than double-injecting
        self.assertIsNone(self.pre("Skill", tool_input={"skill": "coordinator-rules"}))
        self.assertIsNone(self.post("Skill", {"skill": "coordinator-rules"},
                                    {"success": True, "commandName": "coordinator-rules"}))
        call2 = calls("coordinator-rules")
        call2["message"]["content"][0]["id"] = "sk2"
        rows.extend([
            call2,
            user(f"Base directory for this skill: {new.parent}\n\n# ルール\n第2世代\n", isMeta=True),
        ])
        self.write_transcript(*rows)
        self.assertIsNone(self.pre("Bash"))

    def test_live_update_recovers_bash_subshell_read_from_transcript(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/main"
        old_text = ("手順の行を確認する Markdown 本文です。\n" * 12)
        old = self.write(account / "pstack/skills/poteto-mode/SKILL.md", old_text)
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "pstack", "version": "1.0", "generation": 1}]}))
        cmd = f'cat "$(ls -td {account}/pstack*/skills/poteto-mode/SKILL.md | head -1)"'
        self.write_transcript(
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Bash", "id": "b1", "input": {"command": cmd}}]}},
            user([{"type": "tool_result", "tool_use_id": "b1", "content": old_text}],
                 toolUseResult={"stdout": old_text}),
        )
        new_text = ("更新された手順の行を確認する Markdown 本文です。\n" * 12)
        new = self.write(account / "pstack~g2/skills/poteto-mode/SKILL.md", new_text)
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "pstack", "version": "2.0", "generation": 2}]}))
        out = self.pre("Bash")
        self.assertIsNotNone(out)
        self.assertIn(str(new), out["additionalContext"])
        self.assertIn("更新された手順の行", out["additionalContext"])
        self.assertIsNone(self.pre("Bash"))


    def synced_skill(self, generation, body):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/main"
        folder = "sample" if generation == 1 else f"sample~g{generation}"
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "sample", "version": str(generation), "generation": generation}]}))
        return self.write(account / folder / "skills/rules/SKILL.md", body)

    def skill_call(self, call_id):
        row = calls("rules")
        row["message"]["content"][0]["id"] = call_id
        return row

    def skill_body(self, path, call_id, body=None):
        if body is None:
            body = path.read_text(encoding="utf-8")
        return user(f"Base directory for this skill: {path.parent}\n\n{body}",
                    isMeta=True, sourceToolUseID=call_id)

    def test_cold_skill_recall_defers_live_injection(self):
        old = self.synced_skill(1, "Old instructions.\n")
        self.write_transcript(self.skill_call("old"), self.skill_body(old, "old"))
        self.synced_skill(2, "New instructions.\n")

        self.assertIsNone(self.pre("Skill", tool_input={"skill": "rules"}))

    def test_skill_recall_supersedes_whole_read(self):
        old = self.synced_skill(1, "Old instructions.\n")
        self.write_transcript(self.skill_call("old"), self.skill_body(old, "old"))
        self.assertIsNone(self.post_read(old))
        new = self.synced_skill(2, "New instructions.\n")

        self.assertIsNone(self.pre("Skill", tool_input={"skill": "rules"}))
        self.assertIsNone(self.post("Skill", {"skill": "rules"}, {"success": True}))
        self.write_transcript(self.skill_call("old"), self.skill_body(old, "old"),
                              self.skill_call("new"), self.skill_body(new, "new"))
        self.assertIsNone(self.pre("Bash"))
        latest_text = "Latest instructions.\n"
        latest_path = self.synced_skill(3, latest_text)
        notice = self.submit("next")["additionalContext"]
        self.assertIn(str(latest_path), notice)
        self.assertIn("Skill", notice)
        self.assertNotIn(latest_text, notice)
        self.assertIsNone(self.pre("Bash"))

    def test_cold_recovery_prefers_current_skill_body_to_old_whole_read(self):
        old_text = "Old instructions.\n"
        old = self.synced_skill(1, old_text)
        new = self.synced_skill(2, "New instructions.\n")
        self.write_transcript(
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Read", "id": "r1",
                 "input": {"file_path": str(old)}}]}},
            user([{"type": "tool_result", "tool_use_id": "r1", "content": old_text}],
                 toolUseResult={"file": {"startLine": 1, "numLines": 1, "totalLines": 1,
                                         "content": old_text}}),
            self.skill_call("new"), self.skill_body(new, "new"),
        )
        self.assertIsNone(self.pre("Bash"))

    def test_whole_skill_delivery_ends_split_injection(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/main"
        old_ref = self.write(account / "sample/references/guide.md", "Old reference.\n")
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "sample", "version": "1", "generation": 1}]}))
        self.post_read(old_ref)
        long_body = ("新しい手順 " + "📝" * 24 + "\n") * 400
        new_ref = self.write(account / "sample~g2/references/guide.md", long_body)
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "sample", "version": "2", "generation": 2}]}))
        first = self.submit("next")["additionalContext"]
        self.assertIn("1/4", first)
        self.assertLessEqual(len(first.encode("utf-16-le")) // 2, 9000)

        self.assertIsNone(self.pre("Read", tool_input={"file_path": str(new_ref)}))
        self.post_read(new_ref, {"file": {"startLine": 1, "numLines": 400, "totalLines": 400, "content": long_body}})
        for _ in range(4):
            self.assertIsNone(self.pre("Bash"))

    def test_late_old_skill_body_triggers_update_on_next_prompt(self):
        old = self.synced_skill(1, "Old instructions.\n")
        rows = [user("begin"), self.skill_call("old")]
        self.write_transcript(*rows)
        self.assertIsNone(self.submit("begin"))
        self.assertIsNone(self.post("Skill", {"skill": "rules"}, {"success": True},
                                    tool_use_id="old"))
        self.assertIsNone(self.pre("Bash"))
        self.write_transcript(*rows, self.skill_body(old, "old"))

        new_text = "New instructions.\n"
        new_path = self.synced_skill(2, new_text)
        out = self.submit("next")
        self.assertIsNotNone(out)
        self.assertIn(str(new_path), out["additionalContext"])
        self.assertIn("Skill", out["additionalContext"])
        self.assertNotIn(new_text, out["additionalContext"])
        self.assertIsNone(self.pre("Bash"))

    def test_late_current_skill_body_defers_live_injection(self):
        old = self.synced_skill(1, "Old instructions.\n")
        rows = [self.skill_call("old"), self.skill_body(old, "old")]
        self.write_transcript(*rows)
        self.assertIsNone(self.pre("Bash"))
        new = self.synced_skill(2, "New instructions.\n")
        args = {"skill": "rules"}
        self.assertIsNone(self.pre("Skill", tool_input=args))
        rows.append(self.skill_call("new"))
        self.write_transcript(*rows)
        self.assertIsNone(self.post("Skill", args, {"success": True}, tool_use_id="new"))
        self.assertIsNone(self.pre("Bash"))

        self.write_transcript(*rows, self.skill_body(new, "new"))
        self.assertIsNone(self.pre("Bash"))
        latest_text = "Latest instructions.\n"
        latest_path = self.synced_skill(3, latest_text)
        notice = self.submit("next")["additionalContext"]
        self.assertIn(str(latest_path), notice)
        self.assertIn("Skill", notice)
        self.assertNotIn(latest_text, notice)
        self.assertIsNone(self.pre("Bash"))

    def test_missing_skill_body_eventually_releases_pending_update(self):
        old = self.synced_skill(1, "Old instructions.\n")
        self.write_transcript(self.skill_call("old"), self.skill_body(old, "old"))
        self.assertIsNone(self.pre("Bash"))
        new_text = "New instructions.\n"
        new_path = self.synced_skill(2, new_text)
        args = {"skill": "rules"}
        self.assertIsNone(self.pre("Skill", tool_input=args))
        self.assertIsNone(self.post("Skill", args, {"success": True}, tool_use_id="missing"))
        self.assertIsNone(self.pre("Bash"))
        self.transcript.unlink()
        contexts = [out["additionalContext"] for _ in range(20) if (out := self.pre("Bash"))]
        self.assertEqual(len(contexts), 1)
        self.assertIn(str(new_path), contexts[0])
        self.assertIn("Skill", contexts[0])
        self.assertNotIn(new_text, contexts[0])

    def test_compact_current_instructions_require_same_repository(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        first = "Old rules\n原文: example/settings@aaaaaaa"
        current = "New rules\nMore rules\n原文: example/settings@bbbbbbb"
        for index, (initial, file_body, expected) in enumerate([
            (first, None, first),
            (first, "Unmanaged", first),
            (first, current.replace("example/settings", "example/other"), first),
            ("Unmanaged", current, "Unmanaged"),
            (first, current, current),
            ("Project\n    Old rules\n    原文: example/settings@aaaaaaa", current, "Project\n\n" + current),
        ]):
            session = f"case-{index}"
            if file_body:
                self.write(self.home / "current.md", file_body)
            restored, _ = self.compact_rows(user(instruction_block(initial)), BOUNDARY, session_id=session)
            self.assertTrue(restored["additionalContext"].endswith(expected), restored)
            self.assertIsNone(self.pre("Bash", session_id=session))
            if current in expected:
                self.write(self.home / "current.md", current.replace("bbbbbbb", "ccccccc"))
                self.assertIsNone(self.submit("continue", session_id=session))

    def test_compact_excludes_trash_after_bash_substitution(self):
        self.check_moved_notes(True)

    def test_moved_notes_without_state(self):
        self.check_moved_notes(False)

    def test_live_moved_notes(self):
        self.check_moved_notes(False, live=True)

    def test_moved_notes_with_redirect(self):
        self.check_moved_notes(False, redirect=" 2>/dev/null")

    def check_moved_notes(self, with_state, live=False, redirect=""):
        self.env["PROJECTS_CORE_DIR"] = str(self.home)
        skill = self.synced_skill(1, "Rules")
        old = "Old notes read with command substitution.\n" * 10
        self.write(skill.with_name("notes.md"), old)
        args = {"command": f'cat "$(ls -td {self.plugins}/synced/main/sample*/skills/rules/notes.md{redirect} | head -1)"'}
        if with_state:
            self.post("Bash", args, {"stdout": old})
        rows = (
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Bash", "id": "b1", "input": args}]}},
            user([{"type": "tool_result", "tool_use_id": "b1", "content": old}],
                 toolUseResult={"stdout": old}),
            BOUNDARY,
        )
        trash = self.plugins / ".trash/previous/sample"
        trash.parent.mkdir(parents=True)
        skill.parents[2].rename(trash)
        new = self.synced_skill(2, "Rules").with_name("notes.md")
        self.write(new, "Current notes")
        if live:
            self.write_transcript(*rows[:-1])
        else:
            self.compact_rows(*rows)
        context = (self.pre("Bash") or {}).get("additionalContext", "")
        self.assertNotIn(".trash", context)
        self.assertNotIn(old, context)
        self.assertIn(str(new), context)
        self.assertEqual(context.count("Current notes"), 1)
        self.assertIsNone(self.pre("Bash"))

    def test_compact_excludes_trash_in_legacy_state(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        stale = self.write(self.plugins / ".trash/previous/sample/notes.md", "Old notes")
        self.write(self.state / "session.json", json.dumps({
            "files": {str(stale): None}, "before": {}, "after": {}, "skill_bases": [],
        }))
        self.assertIsNone(self.pre("Bash"))
        self.compact_rows(BOUNDARY)
        self.assertIsNone(self.pre("Bash"))

    def test_legacy_state_uses_last_delivered_revision_for_sha_only_updates(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        self.write_transcript(user(instruction_block("First\n原文: example/settings@aaaaaaa")))
        self.write(self.state / "session.json", json.dumps({
            "files": {}, "before": {}, "after": {}, "skill_bases": [],
            "source_revision": "example/settings@bbbbbbb",
        }))
        for sha in ("bbbbbbb", "ccccccc"):
            self.write(self.home / "current.md", f"Updated\n原文: example/settings@{sha}")
            self.assertIsNone(self.pre("Bash"))

    def test_compact_recovers_bash_subshell_read_without_state(self):
        skill = self.synced_skill(1, "Skill instructions.\n")
        old_text = "The original notes were read in full.\n" * 12
        self.write(skill.with_name("notes.md"), old_text)
        cmd = f'cat "$(ls -td {self.plugins}/synced/main/sample*/skills/rules/notes.md | head -1)"'
        rows = (
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Bash", "id": "b1", "input": {"command": cmd}}]}},
            user([{"type": "tool_result", "tool_use_id": "b1", "content": old_text}],
                 toolUseResult={"stdout": old_text}),
            BOUNDARY,
        )
        new = self.synced_skill(2, "New skill instructions.\n").with_name("notes.md")
        new_text = "The updated notes should be restored.\n" * 12
        self.write(new, new_text)

        self.compact_rows(*rows)
        out = self.pre("Bash")
        self.assertIsNotNone(out)
        self.assertIn(str(new), out["additionalContext"])
        self.assertIn(new_text, out["additionalContext"])
        self.assertIsNone(self.pre("Bash"))

    def test_rendered_dynamic_skill_is_current_until_source_changes(self):
        old = self.synced_skill(1, "今日: !`date +%F`\n規則は同じです。\n")
        self.write_transcript(self.skill_call("old"),
                              self.skill_body(old, "old", "今日: 2026-12-04\n規則は同じです。\n"))
        self.assertIsNone(self.pre("Bash"))

        new_text = "今日: !`date -u +%F`\n規則は同じです。\n"
        new_path = self.synced_skill(2, new_text)
        notice = self.submit("next")["additionalContext"]
        self.assertIn(str(new_path), notice)
        self.assertIn("Skill", notice)
        self.assertNotIn("!`date", notice)
        self.assertIsNone(self.pre("Bash"))

    def test_live_project_instructions_skip_sha_only_source_revision_change(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        self.env["PROJECTS_CORE_DIR"] = str(self.home / "core")
        body = "共通ルール\n\n個別ルール\n"
        self.write_transcript(user(instruction_block(body + "原文: example-org/settings@abcdef1（AGENTS.md）")))
        self.write(self.home / "core/current.md", body + "原文: example-org/settings@abcdef2（AGENTS.md）")
        self.assertIsNone(self.pre("Bash"))
        changed = "共通ルール（更新）\n\n個別ルール\n原文: example-org/settings@abcdef3（AGENTS.md）"
        self.write(self.home / "core/current.md", changed)
        self.assertTrue(self.pre("Bash")["additionalContext"].endswith(changed))
        self.assertIsNone(self.pre("Bash"))

    def test_live_update_skips_frontmatter_only_skill_change(self):
        old = self.synced_skill(1, "---\nname: rules\ndescription: old trigger\n---\n# Rules\nSame body.\n")
        self.write_transcript(self.skill_call("old"), self.skill_body(old, "old", "# Rules\nSame body.\n"))
        self.assertIsNone(self.pre("Bash"))
        self.synced_skill(2, "---\nname: rules\ndescription: updated trigger\n---\n# Rules\nSame body.\n")
        self.assertIsNone(self.submit("next"))
        self.assertIsNone(self.pre("Bash"))

    def test_epochs_without_transcript(self):
        old = self.write(self.plugins / "epoch0.md", "previous guide")
        current = self.write(self.plugins / "epoch1.md", "active guide")
        self.post_read(old)
        self.post("Skill", {"skill": "old:skill"})
        self.compact()
        self.pre("Bash")
        self.post_read(current)
        self.compact()
        text = self.pre("Bash")["additionalContext"]
        self.assertIn("active guide", text)
        self.assertIn(str(old), text)
        self.assertNotIn("previous guide", text)
        self.assertNotIn("old:skill", text)

    def read_rows(self, path, body):
        return [
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Read", "id": "r", "input": {"file_path": str(path)}}]}},
            user([{"type": "tool_result", "tool_use_id": "r", "content": body}],
                 toolUseResult={"file": {"startLine": 1, "numLines": 1, "totalLines": 1, "content": body}}),
        ]

    def test_omitted_once(self):
        path = self.write(self.plugins / "epoch0.md", "abandoned guide")
        rows = self.read_rows(path, "abandoned guide")
        outputs = []
        for _ in range(4):
            rows.append(BOUNDARY)
            self.compact_rows(*rows)
            outputs.append((self.pre("Bash") or {}).get("additionalContext", ""))
        self.assertEqual([str(path) in text for text in outputs], [True, True, False, False])
        self.assertNotIn("abandoned guide", outputs[1])

    def test_omitted_read_denied(self):
        path = self.write(self.plugins / "old.md", "old guide")
        rows = self.read_rows(path, "old guide")
        self.compact_rows(*rows, BOUNDARY)
        self.pre("Bash")
        self.compact_rows(*rows, BOUNDARY, BOUNDARY)
        self.assertIsNone(self.pre("Read", tool_input={"file_path": str(path)}))
        text = (self.pre("Bash") or {}).get("additionalContext", "")
        self.assertIn(str(path), text)
        self.assertNotIn("old guide", text)

    def test_pending_omitted_path_survives_denied_read(self):
        path = self.write(self.plugins / "guide.md", "guide")
        self.write(self.state / "session.json", json.dumps({
            "files": {}, "before": {}, "after": {}, "skill_bases": [], "omitted": [str(path)],
        }))
        self.assertIsNone(self.pre("Read", tool_input={"file_path": str(path)}))
        self.assertIn(str(path), (self.pre("Bash") or {}).get("additionalContext", ""))
        self.assertIsNone(self.pre("Bash"))

    def test_removed_project(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        previous = "rollback\n原文: example/settings@aaaaaaa"
        self.write(self.home / "repo", "example/settings\n")
        self.write(self.home / "project-dir", "projects/example\n")
        self.write(self.home / "previous.md", previous)
        self.write(self.home / "current.md", "obsolete\n原文: example/settings@bbbbbbb")
        out = subprocess.check_output([PLUGIN / "tools/projects-core", "init", "--remove"],
                                      env=self.env, text=True)
        self.assertIn("直前の指示: " + str(self.home / "previous.md"), out)
        first, second = self.compact_rows(user(instruction_block(previous)), BOUNDARY)
        self.assertTrue(first["additionalContext"].endswith(previous), first)
        self.assertIsNone(second)
        self.assertIsNone(self.pre("Bash"))

    def test_split_snapshot(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        row = user(instruction_block("initial\n原文: example/settings@aaaaaaa"))
        self.write_transcript(row)
        old = ("old text" * 12 + "\n") * 120 + "原文: example/settings@bbbbbbb"
        new = ("new text" * 12 + "\n") * 120 + "原文: example/settings@ccccccc"
        path = self.write(self.home / "current.md", old)
        first, second = self.hooks["SessionStart"][0]["hooks"]
        a = self.run_hook("SessionStart", first, source="compact")["additionalContext"]
        self.write(path, new)
        b = self.run_hook("SessionStart", second, source="compact")["additionalContext"]
        self.write_transcript(row, BOUNDARY)
        self.assertEqual(a.partition("\n\n")[2] + b.partition("\n\n")[2], old)
        self.assertEqual("".join(self.pre("Bash")["additionalContext"].partition("\n\n")[2]
                                 for _ in range(2)), new)
        self.assertIsNone(self.pre("Bash"))

    def test_restored_instructions_after_state_loss(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        row = user(instruction_block("initial\n原文: example/settings@aaaaaaa"))
        self.write(self.home / "current.md", "current\n原文: example/settings@bbbbbbb")
        first, _ = self.compact_rows(row, BOUNDARY)
        self.write_transcript(row, BOUNDARY, attachment("hook_additional_context",
                                                       content=[first["additionalContext"]]))
        (self.state / "session.json").unlink()
        self.assertIsNone(self.pre("Bash"))

    def test_recover_delivered_instructions(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        for phase in ("compact", "wrapped", "live"):
            with self.subTest(phase=phase):
                initial = "initial\n原文: example/settings@aaaaaaa"
                if phase == "wrapped":
                    initial = "Project\n    " + initial.replace("\n", "\n    ")
                row = user(instruction_block(initial))
                body = "Current\n" + ("rules " * 20 + "\n") * 90
                path = self.write(self.home / "current.md", body + "原文: example/settings@bbbbbbb")
                rows = [row]
                if phase != "live":
                    rows.append(BOUNDARY)
                    outputs = self.compact_rows(*rows, session_id=phase)
                    self.write(path, body + "原文: example/settings@ccccccc")
                else:
                    self.write_transcript(row)
                    outputs = [self.pre("Bash", session_id=phase) for _ in range(2)]
                for output in outputs:
                    rows.append(attachment("hook_additional_context", content=[output["additionalContext"]]))
                self.write_transcript(*rows)
                (self.state / f"{phase}.json").unlink()
                self.assertIsNone(self.pre("Bash", session_id=phase))
                updated = "Changed\n原文: example/settings@ddddddd"
                self.write(path, updated)
                self.assertTrue(self.submit("next", session_id=phase)["additionalContext"].endswith(updated))
                self.assertIsNone(self.pre("Bash", session_id=phase))

    def attached_skill(self, path, body):
        return attachment("invoked_skills", skills=[{
            "name": "sample:rules", "content": f"Base directory for this skill: {path.parent}\n{body}",
        }])

    def attached_file(self, path, body):
        return attachment("file", filename=str(path), content={"file": {
            "startLine": 1, "numLines": 1, "totalLines": 1, "content": body,
        }})

    def test_recover_compact_plugin_bodies(self):
        skill = self.synced_skill(1, "Original")
        notes = self.write(skill.with_name("notes.md"), "Notes")
        guide = self.write(skill.with_name("guide.md"), "Guide")
        rows = [calls("sample:rules"), *self.read_rows(notes, "Notes"), *self.read_rows(guide, "Guide"),
                BOUNDARY, self.attached_skill(skill, "Original"), self.attached_file(notes, "Notes")]
        self.compact_rows(*rows)
        restored = self.pre("Bash")["additionalContext"]
        self.assertIn("Guide", restored)
        self.assertNotIn("Notes", restored)
        self.write_transcript(*rows, attachment("hook_additional_context", content=[restored]))
        (self.state / "session.json").unlink()
        new = self.synced_skill(2, "Changed rules")
        self.write(new.with_name("notes.md"), "Changed notes")
        self.write(new.with_name("guide.md"), "Changed guide")
        text = "".join((self.pre("Bash") or {}).get("additionalContext", "") for _ in range(4))
        for expected in ("sample:rules", "Changed notes", "Changed guide"):
            with self.subTest(expected=expected):
                self.assertEqual(text.count(expected), 1, text)
        self.assertNotIn("Changed rules", text)

    def test_prompt_before_first_tool(self):
        path = self.synced_skill(1, "Original")
        self.compact_rows(calls("sample:rules"), BOUNDARY, self.attached_skill(path, "Original"))
        self.synced_skill(2, "Changed rules")
        text = (self.submit("next") or {}).get("additionalContext", "")
        self.assertIn("sample:rules", text)
        self.assertEqual(len(text.splitlines()), 1)
        self.assertIsNone(self.pre("Bash"))

    def test_replay_hook_after_markdown_update(self):
        skill = self.synced_skill(1, "Original")
        notes = self.write(skill.with_name("notes.md"), "Notes")
        rows = self.read_rows(notes, "Notes")
        self.write_transcript(*rows)
        updated = self.synced_skill(2, "Other")
        self.write(updated.with_name("notes.md"), "updated" * 1500)
        for _ in range(2):
            output = self.pre("Bash")
            rows.append(attachment("hook_additional_context", content=[output["additionalContext"]]))
            self.write_transcript(*rows)
        (self.state / "session.json").unlink()
        self.assertIsNone(self.submit("continue"))

    def test_replay_compact_notice(self):
        body = "---\nname: rules\n---\nOriginal"
        skill = self.synced_skill(1, body)
        rows = [*self.read_rows(skill, body), BOUNDARY]
        self.compact_rows(*rows)
        output = self.pre("Bash")
        self.assertIn("sample:rules", output["additionalContext"])
        self.write_transcript(*rows, attachment("hook_additional_context", content=[output["additionalContext"]]))
        (self.state / "session.json").unlink()
        self.assertIsNone(self.pre("Bash"))
        self.synced_skill(2, "---\nname: rules\n---\nChanged")
        self.assertIn("sample:rules", (self.submit("continue") or {}).get("additionalContext", ""))

    def test_attached_read_skill_missing_at_next_compact(self):
        body = "---\nname: rules\n---\nOriginal"
        path = self.synced_skill(1, body)
        rows = [*self.read_rows(path, body), BOUNDARY, self.attached_file(path, body)]
        self.compact_rows(*rows)
        self.assertIsNone(self.pre("Bash"))
        self.compact_rows(*rows, BOUNDARY)
        text = (self.pre("Bash") or {}).get("additionalContext", "")
        self.assertIn(str(path), text)
        self.assertIn("Read", text)
        self.assertIsNone(self.pre("Bash"))

    def test_distinct_skills_with_same_short_name(self):
        a = self.synced_skill(1, "First")
        b = self.write(self.plugins / "synced/main/other/skills/rules/SKILL.md", "---\nname: rules\n---\nSecond")
        self.post("Skill", {"skill": "rules"}, {"content": f"Base directory for this skill: {a.parent}\nFirst"})
        self.post_read(b)
        self.compact_rows(self.skill_call("a"), self.skill_body(a, "a"), BOUNDARY)
        text = self.pre("Bash")["additionalContext"]
        self.assertIn(str(a), text)
        self.assertIn(str(b), text)
        self.assertIsNone(self.pre("Bash"))

    def test_known_short_skill_not_covered_by_other_attachment(self):
        a = self.synced_skill(1, "First")
        b = self.write(self.plugins / "synced/main/other/skills/rules/SKILL.md", "Second")
        self.compact_rows(self.skill_call("a"), self.skill_body(a, "a"), BOUNDARY,
                          attachment("invoked_skills", skills=[{
                              "name": "other:rules", "content": f"Base directory for this skill: {b.parent}\nSecond",
                          }]))
        self.assertIn(str(a), (self.pre("Bash") or {}).get("additionalContext", ""))

    def test_state_loss_preserves_next_hook_output(self):
        for phase in ("before", "compact", "restored"):
            skill = self.synced_skill(1, "Original")
            notes = self.write(skill.with_name("notes.md"), "Notes")
            rows = [self.skill_call("a"), self.skill_body(skill, "a"), *self.read_rows(notes, "Notes")]
            if phase == "before":
                self.write_transcript(*rows)
                self.pre("Bash", session_id=phase)
            else:
                rows.extend([BOUNDARY, self.attached_skill(skill, "Original")])
                self.compact_rows(*rows, session_id=phase)
                if phase == "restored":
                    output = self.pre("Bash", session_id=phase)
                    rows.append(attachment("hook_additional_context", content=[output["additionalContext"]]))
                    self.write_transcript(*rows)
            state = self.state / f"{phase}.json"
            saved = state.read_bytes()
            new = self.synced_skill(2, "Changed")
            self.write(new.with_name("notes.md"), "Updated notes")
            for hook, arg in ((self.pre, "Bash"), (self.submit, "continue")):
                with self.subTest(phase=phase, hook=hook.__name__):
                    state.write_bytes(saved)
                    warm = hook(arg, session_id=phase)
                    state.unlink()
                    cold = hook(arg, session_id=phase)
                    self.assertIsNotNone(warm)
                    self.assertEqual(cold, warm)

    def test_foreign_or_unmanaged_instructions(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        for initial in ("local", "initial\n原文: example/other@aaaaaaa"):
            row = user(instruction_block(initial))
            for phase in ("before", "after", "lost"):
                with self.subTest(initial=initial, phase=phase):
                    (self.state / "session.json").unlink(missing_ok=True)
                    path = self.write(self.home / "current.md", "first\n原文: example/settings@bbbbbbb")
                    self.write_transcript(row)
                    if phase == "before":
                        self.assertIsNone(self.pre("Bash"))
                    else:
                        self.compact_rows(row, BOUNDARY)
                        if phase == "lost":
                            (self.state / "session.json").unlink()
                    self.write(path, "updated\n原文: example/settings@ccccccc")
                    self.assertIsNone(self.pre("Bash"))

    def test_notice_budget(self):
        path = self.write(self.plugins / "long.md", "𐐀" * 6000)
        for count in (1, 100, 800):
            with self.subTest(count=count):
                names = [f"sample:rules{i:03d}" for i in range(count)]
                self.compact_rows(BOUNDARY, attached(*names), *self.read_rows(path, path.read_text()),
                                  BOUNDARY, session_id=str(count))
                parts = [(self.pre("Bash", session_id=str(count)) or {}).get("additionalContext", "")
                         for _ in range(5)]
                self.assertLessEqual(max(len(p.encode("utf-16-le")) // 2 for p in parts), 9000)
                text = "".join(parts)
                self.assertEqual(text.count("𐐀"), 6000)
                self.assertTrue(all(text.count(name) == 1 for name in names))

    def test_disabled_skills(self):
        for case in ("crlf", "stale", "args"):
            with self.subTest(case=case):
                body = "---\nname: rules\ndisable-model-invocation: true\n---\nCurrent rules"
                if case == "crlf":
                    body = body.replace("\n", "\r\n")
                if case == "args":
                    body += " $ARGUMENTS"
                path = self.synced_skill(1, body)
                if case == "stale":
                    self.compact_rows(calls("rules"), BOUNDARY, attachment("invoked_skills", skills=[{
                        "name": "rules", "content": f"Base directory for this skill: {path.parent}\nOld"
                    }]), session_id=case)
                else:
                    self.post_read(path, session_id=case)
                    self.compact_rows(BOUNDARY, session_id=case)
                text = self.pre("Bash", session_id=case)["additionalContext"]
                self.assertNotIn("Skill ツール", text)
                self.assertIn("Read" if case == "args" else "Current rules", text)
                self.assertNotIn("$ARGUMENTS", text)

    def test_live_disabled_skill_arguments(self):
        path = self.synced_skill(1, "---\nname: rules\n---\nOld")
        self.post_read(path)
        new = self.synced_skill(2, "---\nname: rules\ndisable-model-invocation: true\n---\nNew $ARGUMENTS")
        text = self.pre("Bash")["additionalContext"]
        self.assertIn(str(new), text)
        self.assertIn("Read", text)
        self.assertNotIn("$ARGUMENTS", text)
        self.assertIsNone(self.pre("Bash"))

    def test_cold_changed_skill_same_path(self):
        path = self.synced_skill(1, "---\nname: rules\n---\nNew")
        self.write_transcript(self.skill_call("s"), self.skill_body(path, "s", "Old"))
        self.assertIn(str(path), (self.pre("Bash") or {}).get("additionalContext", ""))
        self.assertIsNone(self.pre("Bash"))

    def test_cold_read_frontmatter(self):
        path = self.synced_skill(1, "---\nname: rules\n---\nSame")
        self.write_transcript(*self.read_rows(path, "---\nname: old\n---\nSame"))
        self.assertIsNone(self.pre("Bash"))

    def test_one_skill_notice(self):
        body = "---\nname: rules\n---\nBody"
        synced = self.synced_skill(1, body)
        cached = self.write(self.plugins / "cache/store/sample/1.2.3/skills/rules/SKILL.md", body)
        for tool in ("Bash", "ToolSearch", "Skill"):
            with self.subTest(tool=tool):
                path = cached if tool == "Bash" else synced
                self.post_read(path, session_id=tool)
                self.compact_rows(calls("sample:rules"), BOUNDARY, session_id=tool)
                first = self.pre(tool, tool_input={"skill": "other"}, session_id=tool)
                second = self.pre("Bash", session_id=tool)
                text = "".join((out or {}).get("additionalContext", "") for out in (first, second))
                self.assertIn("sample:rules", text)
                self.assertEqual(text.count("Skill ツール"), 1)

    def test_cache_skill_name(self):
        path = self.write(self.plugins / "cache/store/sample/1.2.3/skills/rules/SKILL.md",
                          "---\nname: rules\n---\nBody")
        self.post_read(path)
        self.compact_rows(BOUNDARY)
        self.assertIn("sample:rules", self.pre("Bash")["additionalContext"])

    def test_symlinked_home_trash(self):
        link = self.home / "alias"
        link.symlink_to(self.home)
        self.env["HOME"] = str(link)
        path = self.write(link / ".claude/plugins/.trash/old/guide.md", "obsolete")
        state = self.write(self.state / "session.json", json.dumps({
            "files": {str(path): None}, "before": {}, "after": {}, "skill_bases": [],
        }))
        self.compact_rows(BOUNDARY)
        self.assertEqual(json.loads(state.read_text())["compact"]["pending"], [])
        self.assertIsNone(self.pre("Bash"))

    def test_multi_compact_drops_markdown_and_skills_unused_in_previous_epoch(self):
        self.env.update(CLAUDE_CODE_PROJECTS_SESSION="1", PROJECTS_CORE_DIR=str(self.home))
        old_doc = self.write(self.plugins / "plugin/epoch0.md", "epoch 0 abandoned guide")
        other_doc = self.write(self.plugins / "plugin/notes.md", "unused notes")
        skill = self.write(self.plugins / "plugin/skills/rules/SKILL.md", "---\nname: rules\n---\nRules")
        active_doc = self.write(self.plugins / "plugin/epoch1.md", "epoch 1 active guide")
        read_meta = {"file": {"startLine": 1, "numLines": 1, "totalLines": 1}}

        # Epoch 0: read old_doc and call old:skill, then Compact #1
        self.post_read(old_doc, read_meta)
        self.post_read(other_doc, read_meta)
        self.post_read(skill, read_meta)
        rows = [
            calls("old:skill"),
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Read", "id": "r0", "input": {"file_path": str(old_doc)}},
            ]}},
            user([{"type": "tool_result", "tool_use_id": "r0", "content": "epoch 0 abandoned guide"}],
                 toolUseResult=read_meta),
            BOUNDARY,
        ]
        self.compact_rows(*rows)
        first_after_c1 = self.pre("Bash")["additionalContext"]
        self.assertIn("epoch 0 abandoned guide", first_after_c1)
        self.assertIn("old:skill", first_after_c1)

        # Epoch 1: old_doc and old:skill are never used; active_doc and active:skill are used, then Compact #2
        self.post_read(active_doc, read_meta)
        rows.extend([
            calls("active:skill"),
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Read", "id": "r1", "input": {"file_path": str(active_doc)}},
            ]}},
            user([{"type": "tool_result", "tool_use_id": "r1", "content": "epoch 1 active guide"}],
                 toolUseResult=read_meta),
            BOUNDARY,
        ])
        self.compact_rows(*rows)
        after_c2 = self.pre("Bash")["additionalContext"]
        self.assertIn("epoch 1 active guide", after_c2)
        self.assertIn("active:skill", after_c2)
        self.assertNotIn("epoch 0 abandoned guide", after_c2)
        self.assertIn(str(old_doc), after_c2)
        self.assertIn(str(other_doc), after_c2)
        self.assertNotIn("unused notes", after_c2)
        self.assertNotIn(str(skill), after_c2)
        self.assertIn("Read で読み直してください", after_c2)
        self.assertNotIn("old:skill", after_c2)
        self.assertIsNone(self.pre("Bash"))

    def test_callable_skill_read_via_read_or_bash_emits_one_line_notice_instead_of_full_body(self):
        self.env["CLAUDE_CODE_PROJECTS_SESSION"] = "1"
        account = self.plugins / "synced/main"
        long_skill_body = "長い手順本文です。\n" * 400
        callable_old = self.write(
            account / "toolkit/skills/review/SKILL.md",
            f"---\nname: review\ndescription: review skill\n---\n{long_skill_body}",
        )
        noncallable_old = self.write(
            account / "toolkit/skills/manual/SKILL.md",
            "---\nname: manual\ndescription: manual only\ndisable-model-invocation: true\n---\n手動専用本文\n",
        )
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "toolkit", "version": "1.0", "generation": 1}]}))

        self.post_read(callable_old)
        self.post_read(noncallable_old)
        self.compact_rows(BOUNDARY)

        post_compact = self.pre("Bash")["additionalContext"]
        self.assertIn("toolkit:review", post_compact)
        self.assertIn("Skill", post_compact)
        self.assertNotIn("長い手順本文です。", post_compact)
        self.assertIn("手動専用本文", post_compact)
        self.assertIsNone(self.pre("Bash"))

        # Live update to generation 2: callable skill gets 1-line notice; non-callable gets full body
        callable_new = self.write(
            account / "toolkit~g2/skills/review/SKILL.md",
            "---\nname: review\ndescription: review skill\n---\n" + ("更新後の長い手順本文です。\n" * 400),
        )
        self.write(
            account / "toolkit~g2/skills/manual/SKILL.md",
            "---\nname: manual\ndescription: manual only\ndisable-model-invocation: true\n---\n手動専用の更新後本文\n",
        )
        self.write(account / "manifest.json", json.dumps({"plugins": [
            {"name": "toolkit", "version": "2.0", "generation": 2}]}))

        live1 = self.submit("continue")["additionalContext"]
        live2 = (self.pre("Bash") or {}).get("additionalContext", "")
        combined = live1 + "\n" + live2
        self.assertIn(str(callable_new), combined)
        self.assertNotIn("更新後の長い手順本文です。", combined)
        self.assertIn("手動専用の更新後本文", combined)
        self.assertIsNone(self.pre("Bash"))


if __name__ == "__main__":
    unittest.main()
