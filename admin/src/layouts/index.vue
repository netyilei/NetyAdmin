<!-- 💥 这里是一次性加载 LayoutComponents -->
<template>
  <el-watermark id="watermark" :font="font" :content="watermark ? ['NetYadmin'] : ''">
    <component :is="LayoutComponents[layout] ?? LayoutComponents.vertical" />
    <ThemeDrawer />
  </el-watermark>
</template>

<script setup lang="ts" name="layout">
import { type Component, computed, onMounted, reactive, watch } from "vue";

import { LayoutType } from "@/stores/interface";
import { useGlobalStore } from "@/stores/modules/global";
import { useUserStore } from "@/stores/modules/user";
import mittBus from "@/utils/mittBus";

import ThemeDrawer from "./components/ThemeDrawer/index.vue";
import LayoutColumns from "./LayoutColumns/index.vue";
import LayoutTransverse from "./LayoutTransverse/index.vue";
import LayoutVertical from "./LayoutVertical/index.vue";

const LayoutComponents: Record<LayoutType, Component> = {
  vertical: LayoutVertical,
  transverse: LayoutTransverse,
  columns: LayoutColumns
};

const globalStore = useGlobalStore();
const userStore = useUserStore();

onMounted(() => {
  if (userStore.mustChangePassword) mittBus.emit("openPasswordDialog");
});

const isDark = computed(() => globalStore.isDark);
const layout = computed(() => globalStore.layout);
const watermark = computed(() => globalStore.watermark);

const font = reactive({ color: "rgba(0, 0, 0, .15)" });
watch(isDark, () => (font.color = isDark.value ? "rgba(255, 255, 255, .15)" : "rgba(0, 0, 0, .15)"), {
  immediate: true
});
</script>

<style scoped lang="scss">
.layout {
  min-width: 600px;
}
</style>
