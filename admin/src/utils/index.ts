import { toRaw } from "vue";

const mode = import.meta.env.VITE_ROUTER_MODE;

/**
 * @description 获取浏览器默认语言
 * @returns {String}
 */
export function getBrowserLang(): "zh" | "en" {
  // 现代浏览器只有 navigator.language（旧 IE 的 browserLanguage 已废弃）；
  // 按 zh 前缀匹配覆盖 zh-CN / zh-TW / zh-HK / zh-SG 等区域变体
  return navigator.language.toLowerCase().startsWith("zh") ? "zh" : "en";
}

/**
 * @description 获取不同路由模式所对应的 url + params
 * @returns {String}
 */
export function getUrlWithParams() {
  const url = {
    hash: location.hash.substring(1),
    history: location.pathname + location.search
  };
  return url[mode];
}

/**
 * @description 使用递归扁平化菜单，方便添加动态路由
 * @param {Array} menuList 菜单列表
 * @returns {Array}
 */
export function getFlatMenuList(menuList: Menu.MenuOptions[]): Menu.MenuOptions[] {
  // 深拷贝隔离：下游 dynamicRouter 会 delete children / 替换 component，
  // 不能改到 Pinia 里的菜单树。输入是 reactive Proxy（ref 深层响应式），
  // structuredClone 不接受 Proxy，须先 toRaw 还原原始对象图
  const newMenuList = structuredClone(toRaw(menuList));
  const flat: Menu.MenuOptions[] = [];
  const walk = (items: Menu.MenuOptions[]) => {
    for (const item of items) {
      flat.push(item);
      if (item.children?.length) walk(item.children);
    }
  };
  walk(newMenuList);
  return flat;
}

/**
 * @description 使用递归过滤出需要渲染在左侧菜单的列表 (需剔除 isHide == true 的菜单)
 * @param {Array} menuList 菜单列表
 * @returns {Array}
 * */
export function getShowMenuList(menuList: Menu.MenuOptions[]) {
  // 同 getFlatMenuList：先 toRaw 再克隆，避免结构化克隆 reactive Proxy 抛 DataCloneError
  const newMenuList = structuredClone(toRaw(menuList));
  const filter = (items: Menu.MenuOptions[]): Menu.MenuOptions[] =>
    items.filter(item => {
      if (item.children?.length) item.children = filter(item.children);
      return !item.meta?.isHide;
    });
  return filter(newMenuList);
}

/**
 * @description 使用递归找出所有面包屑存储到 pinia/vuex 中
 * @param {Array} menuList 菜单列表
 * @param {Array} parent 父级菜单
 * @param {Object} result 处理后的结果
 * @returns {Object}
 */
export const getAllBreadcrumbList = (
  menuList: Menu.MenuOptions[],
  parent: Menu.MenuOptions[] = [],
  result: Record<string, Menu.MenuOptions[]> = {}
) => {
  for (const item of menuList) {
    result[item.path] = [...parent, item];
    if (item.children) getAllBreadcrumbList(item.children, result[item.path], result);
  }
  return result;
};
