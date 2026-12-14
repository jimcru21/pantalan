/** A Release's name, like v1.2.3: a machine's name, so in Mono. */
export function Release({ name }: { name: string }) {
  return <span className="font-mono text-code">{name}</span>;
}
