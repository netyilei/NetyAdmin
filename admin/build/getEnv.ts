// 构建期环境变量归一：env 文件 → ViteEnv 类型（true/false/数字/JSON 数组转换）。
export function wrapperEnv(envConf: Record<string, string>): ViteEnv {
  const ret: Record<string, unknown> = {};

  for (const envName of Object.keys(envConf)) {
    let realName: unknown = envConf[envName].replace(/\\n/g, "\n");
    realName = realName === "true" ? true : realName === "false" ? false : realName;
    if (envName === "VITE_PORT") realName = Number(realName);
    if (envName === "VITE_PROXY") {
      try {
        realName = JSON.parse(String(realName));
      } catch (error) {
        console.error(error);
      }
    }
    ret[envName] = realName;
  }
  return ret as unknown as ViteEnv;
}
