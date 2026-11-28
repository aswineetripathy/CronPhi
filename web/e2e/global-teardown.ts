import { readFileSync } from "node:fs";
import { join } from "node:path";

export default async function globalTeardown() {
  try {
    const s = JSON.parse(readFileSync(join(import.meta.dirname, ".state", "seed.json"), "utf8")) as { pid: number; gamesPid?: number };
    for (const pid of [s.pid, s.gamesPid]) {
      try {
        if (pid) process.kill(pid, "SIGTERM");
      } catch {
        /* already gone */
      }
    }
  } catch {
    /* no seed */
  }
}
