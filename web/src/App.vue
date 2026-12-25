<script setup>
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import TabBar from './components/TabBar.vue'

const route = useRoute()
const showTab = computed(() => !!route.meta.tab)
</script>

<template>
  <router-view />
  <TabBar v-if="showTab" />
</template>
