import { execFile } from "node:child_process";
import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import type { TestProject } from "vitest/node";

declare module "vitest" {
  interface ProvidedContext {
    publicarClientBinary: string;
  }
}

export default async function ({ provide }: TestProject) {
  const root = resolve(__dirname, "../..");
  const tmp = resolve(root, "tmp");
  await mkdir(tmp, { recursive: true });
  const buildDir = await mkdtemp(join(tmp, "publicar-client-"));
  const binary = join(buildDir, "publicar-client");
  const cleanup = () => rm(buildDir, { recursive: true, force: true });
  try {
    await promisify(execFile)("go", ["build", "-o", binary, "./cmd/publicar-client"], {
      cwd: resolve(root, "go"),
      timeout: 60_000
    });
  } catch (error) {
    await cleanup();
    throw error;
  }
  provide("publicarClientBinary", binary);
  return cleanup;
}
