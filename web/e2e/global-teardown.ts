import { readFileSync } from "node:fs";
import { join } from "node:path";

export default async function globalTeardown() {
  try {
    const { pid } = JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8")) as { pid: number };
    process.kill(pid, "SIGTERM");
  } catch {
    /* already gone */
  }
}
