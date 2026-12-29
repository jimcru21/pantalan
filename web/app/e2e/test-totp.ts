import { createHmac } from "node:crypto";

export const period = 30_000;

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
