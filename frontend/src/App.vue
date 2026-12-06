<template>
  <ToastHost />
  <router-view />
  <TransferDock />
</template>

<script setup lang="ts">
import ToastHost from './components/ToastHost.vue'
import TransferDock from './components/TransferDock.vue'
</script>
