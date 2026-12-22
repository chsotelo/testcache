export function scan(u: string, out: string[]) {
  switch (u) {
    case "x": {
      out.push("case")
    }
    /\/\//.test(u) && out.push("after case")
  }
  return out
}
