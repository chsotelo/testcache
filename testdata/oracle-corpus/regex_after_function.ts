export function later(): Promise<void> {
  return Promise.resolve()
}
/\/\//.test("after function") && later().then(() => "fn")
