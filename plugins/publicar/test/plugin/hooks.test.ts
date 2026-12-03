import { access, readFile } from "node:fs/promises";
import { constants } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

const root = resolve(__dirname, "../..");

describe("plugin hook manifest", () => {
  it("parses hooks/hooks.json", async () => {
    const raw = await readFile(resolve(root, "hooks/hooks.json"), "utf8");
    const hooks = JSON.parse(raw);

    expect(hooks.hooks.PreToolUse[0].matcher).toBe("Skill");
    expect(hooks.hooks.PreToolUse[0].hooks[0].timeout).toBe(5000);
  });

  it("ships an executable skill-chain guard", async () => {
    await access(resolve(root, "tools/publicar-client"), constants.X_OK);
  });

  it("runs through CLAUDE_PLUGIN_ROOT", async () => {
    const raw = await readFile(resolve(root, "hooks/hooks.json"), "utf8");

    const hook = JSON.parse(raw).hooks.PreToolUse[0].hooks[0];

    expect(hook.command).toBe('"${CLAUDE_PLUGIN_ROOT}/tools/publicar-client" hook skill-chain-guard');
  });
});
