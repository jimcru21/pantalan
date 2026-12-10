// Generated credentials for a new Database: letters and digits only, so
// they need no escaping in a connection URL, and a username the engines
// accept (a lowercase letter first, then lowercase letters and digits).
const lower = "abcdefghijklmnopqrstuvwxyz";
const digits = "0123456789";

function pick(chars: string, n: number): string {
  // The modulo's bias over 2^32 is under 1e-8 per character.
  return Array.from(
    crypto.getRandomValues(new Uint32Array(n)),
    (x) => chars[x % chars.length],
  ).join("");
}

export const generatePassword = () => pick(lower + lower.toUpperCase() + digits, 32);
export const generateUsername = () => pick(lower, 1) + pick(lower + digits, 11);
