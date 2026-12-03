import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    include: ["test/plugin/**/*.test.ts"],
    environment: "node",
    globalSetup: "./test/plugin/build-publicar-client.ts",
    pool: "forks"
  }
});
