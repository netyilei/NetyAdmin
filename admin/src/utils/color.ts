import { ElMessage } from "element-plus";

/**
 * @description hex颜色转rgb颜色
 * @param {String} str 颜色值字符串
 * @returns {Number[]} 返回处理后的颜色值
 */
export function hexToRgb(str: string): number[] {
  let reg = /^#?[0-9A-Fa-f]{6}$/;
  if (!reg.test(str)) {
    ElMessage.warning("输入错误的hex");
    return [];
  }
  const hexs = str.replace("#", "").match(/../g);
  if (!hexs || hexs.length < 3) return [];
  return hexs.slice(0, 3).map(h => parseInt(h, 16));
}

/**
 * @description rgb颜色转Hex颜色
 * @param {Number} r 代表红色
 * @param {Number} g 代表绿色
 * @param {Number} b 代表蓝色
 * @returns {String} 返回处理后的颜色值
 */
export function rgbToHex(r: number, g: number, b: number): string {
  let reg = /^[0-9]{1,3}$/;
  if (!reg.test(String(r)) || !reg.test(String(g)) || !reg.test(String(b))) {
    ElMessage.warning("输入错误的rgb颜色值");
    return "";
  }
  let hexs = [r.toString(16), g.toString(16), b.toString(16)];
  for (let i = 0; i < 3; i++) if (hexs[i].length == 1) hexs[i] = `0${hexs[i]}`;
  return `#${hexs.join("")}`;
}

/**
 * @description 加深颜色值
 * @param {String} color 颜色值字符串
 * @param {Number} level 加深的程度，限0-1之间
 * @returns {String} 返回处理后的颜色值
 */
export function getDarkColor(color: string, level: number): string {
  let reg = /^#?[0-9A-Fa-f]{6}$/;
  if (!reg.test(color)) {
    ElMessage.warning("输入错误的hex颜色值");
    return color;
  }
  let rgb = hexToRgb(color);
  for (let i = 0; i < 3; i++) rgb[i] = Math.round(20.5 * level + rgb[i] * (1 - level));
  return rgbToHex(rgb[0], rgb[1], rgb[2]);
}

/**
 * @description 变浅颜色值
 * @param {String} color 颜色值字符串
 * @param {Number} level 加深的程度，限0-1之间
 * @returns {String} 返回处理后的颜色值
 */
export function getLightColor(color: string, level: number): string {
  let reg = /^#?[0-9A-Fa-f]{6}$/;
  if (!reg.test(color)) {
    ElMessage.warning("输入错误的hex颜色值");
    return color;
  }
  let rgb = hexToRgb(color);
  for (let i = 0; i < 3; i++) rgb[i] = Math.round(255 * level + rgb[i] * (1 - level));
  return rgbToHex(rgb[0], rgb[1], rgb[2]);
}
