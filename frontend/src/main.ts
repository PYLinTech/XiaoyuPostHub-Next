import { createApp } from 'vue'
import './styles/app.css'
import App from './App.vue'
import router from './router'
import { ensureServiceWorker } from './delivery/sw'

void ensureServiceWorker()

createApp(App).use(router).mount('#app')
