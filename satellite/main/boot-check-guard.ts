// boot-check-guard.ts — imported first by main.ts (#300).
//
// In a boot check (RECK_BOOT_CHECK=1) nobody is at the screen: an uncaught
// error in the main process would otherwise open Electron's modal "A
// JavaScript error occurred" box and hang the check until someone clicks
// it. Here it becomes the verdict line instead, and the process exits.
import { installBootCheckGuard } from "./boot-check-mode";

installBootCheckGuard(process);
