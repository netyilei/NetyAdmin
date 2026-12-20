<script setup lang="ts" name="ContentRichTextEditor">
// TipTap 最小富文本：标题 H2/H3、粗斜下划线/删除线、颜色、对齐、列表、引用、代码块、
// 分隔线、链接、图片（走 content 图片上传端点）、清除格式；输出 TipTap JSON。
import { ElMessage, ElMessageBox } from "element-plus";
import { Color } from "@tiptap/extension-color";
import Image from "@tiptap/extension-image";
import Placeholder from "@tiptap/extension-placeholder";
import TextAlign from "@tiptap/extension-text-align";
import { TextStyle } from "@tiptap/extension-text-style";
import StarterKit from "@tiptap/starter-kit";
import { EditorContent, useEditor } from "@tiptap/vue-3";
import { ref, watch } from "vue";

import { contentApi } from "@/api/modules/content";
import { CONTENT_IMAGE_ACCEPT, CONTENT_TITLE_COLORS, contentImageError } from "@/views/content/constants";

const props = defineProps<{ modelValue?: Record<string, unknown> | null }>();
const emit = defineEmits<{ (e: "update:modelValue", value: Record<string, unknown>): void }>();

// richLinkAllowed 镜像后端 content/domain.richtext.go validLinkURL 契约（D10：
// 前端只允许产出后端白名单接受的链接——粘贴/自动链接/手输同口径）：
// 长度 ≤1024、无控制字符；站内相对路径须单斜杠开头（禁 // 与反斜杠）；
// http/https 须有主机；mailto 须有内容。
const RICH_LINK_MAX_LEN = 1024;
const richLinkAllowed = (raw: string): boolean => {
  const v = raw.trim();
  if (!v || v.length > RICH_LINK_MAX_LEN) return false;
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f]/.test(v)) return false;
  if (v.startsWith("/")) return !v.startsWith("//") && !v.includes("\\");
  try {
    const u = new URL(v);
    if (u.protocol === "http:" || u.protocol === "https:") return !!u.host;
    if (u.protocol === "mailto:") return u.pathname.length > 0 || v.length > "mailto:".length;
    return false;
  } catch {
    return false;
  }
};

// SafeImage：粘贴的外部图片仅接受 http(s) 绝对地址（镜像后端 image src 校验；
// 相对/data: 源贴入时丢弃，避免保存被后端整篇拒绝）。
const SafeImage = Image.extend({
  parseHTML() {
    return [
      {
        tag: "img[src]",
        getAttrs: (el: unknown) => {
          const src = (el as HTMLElement).getAttribute("src") ?? "";
          return /^https?:\/\/[^\s]+$/i.test(src) ? null : false;
        }
      }
    ];
  }
});

const emptyDoc = { type: "doc", content: [{ type: "paragraph" }] };
const colors = CONTENT_TITLE_COLORS;
const fileInput = ref<HTMLInputElement | null>(null);
const uploading = ref(false);

const editor = useEditor({
  content: props.modelValue ?? emptyDoc,
  extensions: [
    StarterKit.configure({
      heading: { levels: [2, 3] },
      code: false, // 工具栏不提供行内代码；避免产出服务端白名单外的 code mark
      link: { openOnClick: false, autolink: true, isAllowedUri: url => richLinkAllowed(url) }
    }),
    TextAlign.configure({ types: ["heading", "paragraph"], alignments: ["left", "center", "right"] }),
    TextStyle,
    Color,
    SafeImage.configure({ inline: false, allowBase64: false }),
    Placeholder.configure({ placeholder: "请输入正文…" })
  ],
  onUpdate: ({ editor: ed }) => emit("update:modelValue", ed.getJSON() as Record<string, unknown>)
});

watch(
  () => props.modelValue,
  value => {
    const ed = editor.value;
    if (!ed) return;
    const cur = JSON.stringify(ed.getJSON());
    const next = JSON.stringify(value ?? emptyDoc);
    if (cur !== next) ed.commands.setContent(value ?? emptyDoc, { emitUpdate: false });
  }
);

const run = (fn: () => void) => {
  if (!editor.value) return;
  fn();
};

const toggleBold = () => run(() => editor.value!.chain().focus().toggleBold().run());
const toggleItalic = () => run(() => editor.value!.chain().focus().toggleItalic().run());
const toggleUnderline = () => run(() => editor.value!.chain().focus().toggleUnderline().run());
const toggleStrike = () => run(() => editor.value!.chain().focus().toggleStrike().run());
const toggleHeading = (level: 2 | 3) => run(() => editor.value!.chain().focus().toggleHeading({ level }).run());
const toggleBullet = () => run(() => editor.value!.chain().focus().toggleBulletList().run());
const toggleOrdered = () => run(() => editor.value!.chain().focus().toggleOrderedList().run());
const toggleBlockquote = () => run(() => editor.value!.chain().focus().toggleBlockquote().run());
const toggleCodeBlock = () => run(() => editor.value!.chain().focus().toggleCodeBlock().run());
const insertRule = () => run(() => editor.value!.chain().focus().setHorizontalRule().run());
const clearFormat = () => run(() => editor.value!.chain().focus().clearNodes().unsetAllMarks().run());
const setAlign = (align: "left" | "center" | "right") => run(() => editor.value!.chain().focus().setTextAlign(align).run());
const setColor = (color: string) => run(() => editor.value!.chain().focus().setColor(color).run());
const unsetColor = () => run(() => editor.value!.chain().focus().unsetColor().run());

const setLink = async () => {
  const ed = editor.value;
  if (!ed) return;
  const prev = (ed.getAttributes("link").href as string) ?? "";
  try {
    const { value } = await ElMessageBox.prompt("链接地址（http/https/mailto/站内 / 路径）", "插入链接", {
      inputValue: prev,
      inputPattern: /^\S+$/,
      inputErrorMessage: "链接不能为空且不能含空白"
    });
    if (!richLinkAllowed(value)) {
      ElMessage.error("链接格式不合法：仅支持 http(s)://、mailto: 或 / 开头的站内路径");
      return;
    }
    ed.chain().focus().setLink({ href: value.trim() }).run();
  } catch {
    // 用户取消
  }
};
const unsetLink = () => run(() => editor.value!.chain().focus().unsetLink().run());
const isActive = (name: string, attrs?: Record<string, unknown>) => !!editor.value?.isActive(name, attrs);

const onPickImage = () => fileInput.value?.click();
const onFileChange = async (e: Event) => {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = "";
  if (!file) return;
  const imageErr = contentImageError(file);
  if (imageErr) {
    ElMessage.error(imageErr);
    return;
  }
  uploading.value = true;
  try {
    const { data } = await contentApi.uploadImage(file);
    editor.value?.chain().focus().setImage({ src: data.url, alt: file.name }).run();
  } finally {
    uploading.value = false;
  }
};
</script>

<template>
  <div class="rich-editor">
    <div v-if="editor" class="toolbar">
      <button type="button" :class="{ active: isActive('heading', { level: 2 }) }" @click="toggleHeading(2)">H2</button>
      <button type="button" :class="{ active: isActive('heading', { level: 3 }) }" @click="toggleHeading(3)">H3</button>
      <button type="button" :class="{ active: isActive('bold') }" @click="toggleBold"><b>B</b></button>
      <button type="button" :class="{ active: isActive('italic') }" @click="toggleItalic"><i>I</i></button>
      <button type="button" :class="{ active: isActive('underline') }" @click="toggleUnderline"><u>U</u></button>
      <button type="button" :class="{ active: isActive('strike') }" @click="toggleStrike"><s>S</s></button>
      <span class="sep" />
      <button
        v-for="c in colors"
        :key="c"
        type="button"
        class="color-dot"
        :style="{ background: c }"
        :title="'文字颜色 ' + c"
        @click="setColor(c)"
      />
      <button type="button" @click="unsetColor">默认色</button>
      <span class="sep" />
      <button type="button" :class="{ active: isActive('paragraph', { textAlign: 'left' }) }" @click="setAlign('left')">
        左
      </button>
      <button type="button" :class="{ active: isActive('paragraph', { textAlign: 'center' }) }" @click="setAlign('center')">
        中
      </button>
      <button type="button" :class="{ active: isActive('paragraph', { textAlign: 'right' }) }" @click="setAlign('right')">
        右
      </button>
      <span class="sep" />
      <button type="button" :class="{ active: isActive('bulletList') }" @click="toggleBullet">• 列表</button>
      <button type="button" :class="{ active: isActive('orderedList') }" @click="toggleOrdered">1. 列表</button>
      <button type="button" :class="{ active: isActive('blockquote') }" @click="toggleBlockquote">引用</button>
      <button type="button" :class="{ active: isActive('codeBlock') }" @click="toggleCodeBlock">代码块</button>
      <button type="button" @click="insertRule">分隔线</button>
      <span class="sep" />
      <button type="button" :class="{ active: isActive('link') }" @click="setLink">链接</button>
      <button v-if="isActive('link')" type="button" @click="unsetLink">取消链接</button>
      <button type="button" :disabled="uploading" @click="onPickImage">{{ uploading ? "上传中…" : "图片" }}</button>
      <button type="button" @click="clearFormat">清除格式</button>
    </div>
    <EditorContent :editor="editor" class="editor-body" />
    <input ref="fileInput" type="file" :accept="CONTENT_IMAGE_ACCEPT" hidden @change="onFileChange" />
  </div>
</template>

<style scoped lang="scss">
.rich-editor {
  border: 1px solid var(--el-border-color);
  border-radius: 4px;
  background: var(--el-bg-color);
}
.toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  align-items: center;
  padding: 8px;
  border-bottom: 1px solid var(--el-border-color-lighter);
  button {
    min-width: 28px;
    height: 28px;
    padding: 0 7px;
    cursor: pointer;
    background: transparent;
    border: 1px solid transparent;
    border-radius: 4px;
    color: var(--el-text-color-regular);
    font-size: 12px;
    &:hover {
      background: var(--el-fill-color-light);
    }
    &.active {
      color: var(--el-color-primary);
      background: var(--el-color-primary-light-9);
      border-color: var(--el-color-primary-light-5);
    }
    &:disabled {
      cursor: not-allowed;
      opacity: 0.5;
    }
  }
  .sep {
    width: 1px;
    height: 18px;
    margin: 0 4px;
    background: var(--el-border-color);
  }
  .color-dot {
    width: 18px;
    min-width: 18px;
    height: 18px;
    padding: 0;
    border: 1px solid var(--el-border-color);
    border-radius: 50%;
  }
}
.editor-body {
  :deep(.ProseMirror) {
    min-height: 420px;
    max-height: 62vh;
    padding: 14px 16px;
    overflow-y: auto;
    outline: none;
    line-height: 1.7;
    p {
      margin: 0 0 10px;
    }
    h2,
    h3 {
      margin: 16px 0 8px;
    }
    blockquote {
      margin: 8px 0;
      padding-left: 12px;
      border-left: 3px solid var(--el-border-color);
      color: var(--el-text-color-secondary);
    }
    pre {
      padding: 10px 12px;
      overflow-x: auto;
      background: var(--el-fill-color-light);
      border-radius: 4px;
    }
    img {
      max-width: 100%;
      height: auto;
    }
    p.is-editor-empty:first-child::before {
      float: left;
      height: 0;
      color: var(--el-text-color-placeholder);
      content: attr(data-placeholder);
      pointer-events: none;
    }
  }
}
</style>
