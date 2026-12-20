// 内容模块前端共享常量（颜色预设/图片上传约束——与后端白名单一致）。
export const CONTENT_DEFAULT_TITLE_COLOR = "#303133"; // 与后端 domain.DefaultTitleColor 一致
export const CONTENT_TITLE_COLORS = [
  CONTENT_DEFAULT_TITLE_COLOR,
  "#E53935",
  "#FB8C00",
  "#43A047",
  "#1E88E5",
  "#8E24AA",
  "#616161"
];
export const CONTENT_IMAGE_TYPES = ["image/jpeg", "image/png", "image/webp", "image/gif"];
export const CONTENT_IMAGE_ACCEPT = CONTENT_IMAGE_TYPES.join(",");
export const CONTENT_IMAGE_MAX_BYTES = 5 * 1024 * 1024;

/** 返回空串=校验通过；否则返回错误提示。 */
export function contentImageError(file: File): string {
  if (!CONTENT_IMAGE_TYPES.includes(file.type)) return "仅支持 JPG/PNG/WebP/GIF 图片";
  if (file.size > CONTENT_IMAGE_MAX_BYTES) return "图片不能超过 5MB";
  return "";
}
