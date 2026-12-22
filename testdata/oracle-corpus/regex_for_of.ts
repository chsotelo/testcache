export function scan(u: string, out: string[]) {
  for (const m of /\/\//[Symbol.split](u).concat("in header")
  ) out.push(m)
  const of = 4
  const half = of / 2 // of is a name here
  const ratio = half! / 2 // postfix
  return [out, ratio, "tail"]
}
