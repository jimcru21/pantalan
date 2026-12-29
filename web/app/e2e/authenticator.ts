import { execFile } from "node:child_process";
import { createHmac } from "node:crypto";
import { setTimeout } from "node:timers/promises";
import { promisify } from "node:util";
import { type Page, request } from "@playwright/test";
import type {
  AuthenticatorSetupResponse,
  RecoveryCodesResponse,
  SignInResponse,
} from "../src/api/generated/httpapi";
import { serverFromEnv } from "./server";

const period = 30_000;

/** Each smoke test can have a new authenticator without waiting for TOTP replay protection. */
export async function freshEnrollmentCode() {
  const run = promisify(execFile);
  const bin = process.env.PANTALAN_SMOKE_BIN!;
  const options = {
    env: { ...process.env, PANTALAN_DATA_DIR: process.env.PANTALAN_SMOKE_DATA_DIR },
  };
  await run(bin, ["admin", "reset-mfa"], options);
  const { stdout } = await run(bin, ["admin", "enrollment-code"], options);
  return stdout.trim();
}

/** A test authenticator using the standard six-digit, SHA-1, 30-second TOTP parameters. */
export function authenticatorCode(secret: string, step = Math.floor(Date.now() / period)) {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  const key: number[] = [];
  let bits = 0;
  let value = 0;
  for (const character of secret) {
    const digit = alphabet.indexOf(character);
    if (digit < 0) throw new Error("Invalid test authenticator key");
    value = (value << 5) | digit;
    bits += 5;
    if (bits >= 8) key.push((value >>> (bits -= 8)) & 255);
  }
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(step));
  const digest = createHmac("sha1", Buffer.from(key)).update(counter).digest();
  return String((digest.readUInt32BE(digest.readUInt8(19) & 15) & 0x7fffffff) % 1_000_000).padStart(
    6,
    "0",
  );
}

export type SmokeAdmin = {
  username: string;
  password: string;
  verifySignIn: (page: Page) => Promise<void>;
  signIn: (page: Page, keyboard?: boolean) => Promise<void>;
};

export async function enrolledAdmin(): Promise<SmokeAdmin> {
  const { url, username, password } = serverFromEnv();
  const enrollment = await freshEnrollmentCode();
  const api = await request.newContext({
    baseURL: url,
    ignoreHTTPSErrors: true,
    extraHTTPHeaders: { Origin: url },
  });
  let setup: AuthenticatorSetupResponse;
  let used: number;
  try {
    const post = async <T>(endpoint: string, data: object, status: number): Promise<T> => {
      const response = await api.post(`/api/v1/sessions${endpoint}`, { data });
      if (response.status() !== status)
        throw new Error(`Preparing smoke Admin: ${endpoint} returned ${response.status()}`);
      if (status === 204) return undefined as T;
      return (await response.json()) as T;
    };
    const { challenge } = await post<SignInResponse>("", { username, password }, 202);
    setup = await post<AuthenticatorSetupResponse>(
      "/authorize",
      { challenge, method: "enrollment", code: enrollment },
      200,
    );
    used = Math.floor(Date.now() / period) - 1;
    const verified = await post<RecoveryCodesResponse>(
      "/verify",
      { challenge: setup.challenge, code: authenticatorCode(setup.secret, used) },
      200,
    );
    await post<void>("/confirm", { challenge: verified.challenge, saved: true }, 204);
  } finally {
    await api.dispose();
  }

  const verifySignIn = async (page: Page) => {
    const field = page.getByLabel("Authenticator code", { exact: true });
    await field.waitFor();
    // Use at most the next accepted step for callers that sign in twice in one test.
    let next = Math.max(used + 1, Math.floor(Date.now() / period));
    while (next > Math.floor(Date.now() / period) + 1) {
      await setTimeout(period - (Date.now() % period));
      next = Math.max(used + 1, Math.floor(Date.now() / period));
    }
    used = next;
    await field.fill(authenticatorCode(setup.secret, used));
    await field.press("Enter");
  };

  return {
    username,
    password,
    verifySignIn,
    async signIn(page, keyboard = false) {
      await page.getByLabel("Username", { exact: true }).fill(username);
      await page.getByLabel("Password", { exact: true }).fill(password);
      const signIn = page.getByRole("button", { name: "Sign in", exact: true });
      if (keyboard) await signIn.press("Enter");
      else await signIn.click();
      await verifySignIn(page);
    },
  };
}
