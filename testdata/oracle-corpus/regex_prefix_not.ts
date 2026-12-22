export function scan(u: string, out: string[]) {
  out.push("start")
  !/^\/\//.test(u) && out.push("rel")
  !/^\/\//.test(u) && out.push("abs")
  return out
}
