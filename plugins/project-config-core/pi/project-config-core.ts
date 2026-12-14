import { createHash } from "node:crypto";
import { existsSync, readFileSync, realpathSync, statSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { dirname, isAbsolute, join, resolve } from "node:path";

export interface WorktreeBinding {
	cwd: string;
	project?: string;
	instructions_path: string;
	skills_root?: string;
}

export interface ResolvedProjectConfig {
	instructions: string;
	instructionsPath: string;
	skillsRoot?: string;
	project?: string;
}

export interface PiExtensionAPI {
	on(
		event: "resources_discover",
		handler: (event: { cwd: string; reason: string }) => { skillPaths?: string[] } | void,
	): () => void;
	on(
		event: "before_agent_start",
		handler: (
			event: { systemPrompt: string; prompt?: string },
			ctx: { cwd: string },
		) => { systemPrompt?: string } | void,
	): () => void;
}

const BLOCK_START = "<project-config-core-instructions>";
const BLOCK_END = "</project-config-core-instructions>";

export function canonicalPath(raw: string): string {
	const abs = resolve(raw.trim());
	return evalExistingPrefix(abs);
}

function evalExistingPrefix(abs: string): string {
	try {
		return realpathSync(abs);
	} catch {
		const parent = dirname(abs);
		if (parent === abs) {
			return abs;
		}
		const base = abs.slice(parent.length).replace(/^[/\\]+/, "");
		return join(evalExistingPrefix(parent), base);
	}
}

export function orcaProjectsRoot(env: NodeJS.ProcessEnv = process.env): string {
	const explicit = env.ORCA_PROJECTS_DIR?.trim();
	if (explicit) {
		return resolve(explicit);
	}
	const home = env.HOME?.trim() || homedir();
	if (!home) {
		return join(tmpdir(), "orca-projects");
	}
	return join(home, ".local", "share", "orca-projects");
}

export function bindingsDir(env: NodeJS.ProcessEnv = process.env): string {
	const explicit = env.PROJECT_CONFIG_CORE_BINDINGS_DIR?.trim();
	if (explicit) {
		return resolve(explicit);
	}
	return join(orcaProjectsRoot(env), "worktree-bindings");
}

export function lookupWorktreeBinding(
	cwd: string,
	env: NodeJS.ProcessEnv = process.env,
): WorktreeBinding | null {
	if (!cwd || !cwd.trim()) {
		return null;
	}
	const dir = bindingsDir(env);
	let cur = canonicalPath(cwd);
	while (true) {
		const key = createHash("sha256").update(cur, "utf8").digest("hex");
		const candidate = join(dir, `${key}.json`);
		if (existsSync(candidate)) {
			try {
				const parsed = JSON.parse(readFileSync(candidate, "utf8")) as Partial<WorktreeBinding>;
				if (typeof parsed.instructions_path === "string" && parsed.instructions_path.length > 0) {
					return {
						cwd: typeof parsed.cwd === "string" ? parsed.cwd : cur,
						project: typeof parsed.project === "string" ? parsed.project : undefined,
						instructions_path: parsed.instructions_path,
						skills_root:
							typeof parsed.skills_root === "string" && parsed.skills_root.length > 0
								? parsed.skills_root
								: undefined,
					};
				}
			} catch {
				// Ignore malformed binding files and fail open.
			}
		}
		const parent = dirname(cur);
		if (parent === cur) {
			break;
		}
		cur = parent;
	}
	return null;
}

function readUtf8IfRegular(filePath: string): string | null {
	try {
		if (!isAbsolute(filePath) || !statSync(filePath).isFile()) {
			return null;
		}
		const text = readFileSync(filePath, "utf8");
		return text.length > 0 ? text : null;
	} catch {
		return null;
	}
}

export function resolveProjectConfigForCwd(
	cwd: string,
	env: NodeJS.ProcessEnv = process.env,
): ResolvedProjectConfig | null {
	const explicitFile = env.PROJECT_CONFIG_CORE_INSTRUCTIONS_FILE?.trim();
	const explicitSkills = env.PROJECT_CONFIG_CORE_SKILLS_ROOT?.trim();
	if (explicitFile) {
		const resolved = resolve(explicitFile);
		const text = readUtf8IfRegular(resolved);
		if (text !== null) {
			return {
				instructions: text,
				instructionsPath: resolved,
				skillsRoot: explicitSkills ? resolve(explicitSkills) : undefined,
			};
		}
	}

	const wb = lookupWorktreeBinding(cwd, env);
	if (wb) {
		const text = readUtf8IfRegular(wb.instructions_path);
		if (text !== null) {
			return {
				instructions: text,
				instructionsPath: wb.instructions_path,
				skillsRoot: explicitSkills ? resolve(explicitSkills) : wb.skills_root,
				project: wb.project,
			};
		}
	}

	const stateDir = env.PROJECT_CONFIG_CORE_DIR?.trim() || env.PROJECTS_CORE_DIR?.trim();
	if (stateDir || env.ORCA_PROJECTS_SESSION === "1") {
		const base = stateDir ? resolve(stateDir) : "/mnt/project-files/project-config-core";
		const currentPath = join(base, "current.md");
		const text = readUtf8IfRegular(currentPath);
		if (text !== null) {
			return {
				instructions: text,
				instructionsPath: currentPath,
				skillsRoot: explicitSkills ? resolve(explicitSkills) : undefined,
			};
		}
	}

	return null;
}

export function applyInstructionsToSystemPrompt(
	basePrompt: string,
	instructions: string,
): string {
	const trimmed = instructions.trim();
	if (!trimmed) {
		return basePrompt;
	}
	const block = `${BLOCK_START}\n${trimmed}\n${BLOCK_END}`;
	const startIdx = basePrompt.indexOf(BLOCK_START);
	const endIdx = basePrompt.indexOf(BLOCK_END);
	if (startIdx >= 0 && endIdx > startIdx) {
		const before = basePrompt.slice(0, startIdx).trimEnd();
		const after = basePrompt.slice(endIdx + BLOCK_END.length).trimStart();
		return [before, block, after].filter((part) => part.length > 0).join("\n\n");
	}
	if (!basePrompt.trim()) {
		return block;
	}
	return `${basePrompt.trimEnd()}\n\n${block}`;
}

export default function projectConfigCorePiExtension(pi: PiExtensionAPI): void {
	pi.on("resources_discover", (event) => {
		const cfg = resolveProjectConfigForCwd(event.cwd);
		if (cfg?.skillsRoot && existsSync(cfg.skillsRoot)) {
			return { skillPaths: [cfg.skillsRoot] };
		}
	});

	pi.on("before_agent_start", (event, ctx) => {
		const cfg = resolveProjectConfigForCwd(ctx.cwd);
		if (!cfg) {
			return;
		}
		const nextPrompt = applyInstructionsToSystemPrompt(event.systemPrompt ?? "", cfg.instructions);
		if (nextPrompt !== event.systemPrompt) {
			return { systemPrompt: nextPrompt };
		}
	});
}
