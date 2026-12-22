export function scan(u: string, out: string[]) {
  if (u) {
    out.push("if")
  }
  /[/*]/.test(u) && out.push("after if")
  const obj = { a: 1 } // trailing
  return [out, obj, "tail"]
}
