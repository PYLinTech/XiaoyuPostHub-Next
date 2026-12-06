<template>
  <ToastHost />
  <DialogHost />
  <router-view />
  <TransferDock />
</template>

<script setup lang="ts">
import DialogHost from './components/DialogHost.vue'
import ToastHost from './components/ToastHost.vue'
import TransferDock from './components/TransferDock.vue'
</script>
