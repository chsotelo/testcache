export function scan(u: string, out: string[]) {
  label: {
    out.push("block")
  }
  /\/\//.test(u) && out.push("after label")
  return out
}
