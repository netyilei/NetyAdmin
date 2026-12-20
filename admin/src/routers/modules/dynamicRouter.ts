import { ElNotification } from "element-plus";
import { RouteRecordRaw } from "vue-router";

import { LOGIN_URL } from "@/config";
import { StatusCode } from "@/constants/status-codes";
import router from "@/routers/index";
import { useAuthStore } from "@/stores/modules/auth";
import { useUserStore } from "@/stores/modules/user";

/** 路由初始化失败时视为鉴权终态的码（仅这些码清 token 跳登录；网络/服务
 * 异常保留会话，刷新后可重试——审计 #40）。 */
const AUTH_TERMINAL_CODES: ReadonlySet<string> = new Set([
  StatusCode.CodeUnauthorized,
  StatusCode.CodePermissionDenied,
  StatusCode.CodeTokenMissing,
  StatusCode.CodeTokenInvalid,
  StatusCode.CodeTokenExpired,
  StatusCode.CodeTokenRevoked,
  StatusCode.CodeAccountDisabled
]);

// 引入 views 文件夹下所有 vue 文件
const modules = import.meta.glob("@/views/**/*.vue");

/**
 * @description 初始化动态路由
 */
export const initDynamicRouter = async () => {
  const userStore = useUserStore();
  const authStore = useAuthStore();

  try {
    // 1.获取菜单列表 && 按钮权限列表（并行，减少首屏串行等待）
    await Promise.all([authStore.getAuthMenuList(), authStore.getAuthButtonList()]);

    // 2.判断当前用户有没有菜单权限
    if (!authStore.authMenuListGet.length) {
      ElNotification({
        title: "无权限访问",
        message: "当前账号无任何菜单权限，请联系系统管理员！",
        type: "warning",
        duration: 3000
      });
      userStore.setToken("");
      userStore.setRefreshToken("");
      router.replace(LOGIN_URL);
      return Promise.reject("No permission");
    }

    // 3.添加动态路由
    authStore.flatMenuListGet.forEach(item => {
      if (item.children) {
        delete item.children;
      }

      if (item.component && typeof item.component == "string") {
        item.component = modules["/src/views" + item.component + ".vue"];
      }

      if (item.meta.isFull) {
        router.addRoute(item as unknown as RouteRecordRaw);
      } else {
        router.addRoute("layout", item as unknown as RouteRecordRaw);
      }
    });
  } catch (error) {
    // 仅鉴权终态码清 token 跳登录；网络/服务不可用保留会话（重试不丢登录态）
    const code = (error as { code?: unknown } | null)?.code;
    if (typeof code === "string" && AUTH_TERMINAL_CODES.has(code)) {
      userStore.setToken("");
      userStore.setRefreshToken("");
      router.replace(LOGIN_URL);
    }
    return Promise.reject(error);
  }
};
