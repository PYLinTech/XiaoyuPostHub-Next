import { createApp } from 'vue'
import App from './App.vue'
import { router } from './router'
import { installUnauthorizedHandler } from './stores/session'
import { initTheme } from './stores/theme'
import { ensureServiceWorker } from './delivery/sw'
import { describeError, logError } from './lib/async'
import { useToasts } from './stores/toast'
import './styles/remixicon.css'
import './styles/app.css'
import './styles/admin.css'

initTheme()
installUnauthorizedHandler()
void ensureServiceWorker()

const app = createApp(App)

let reported = ''
app.config.errorHandler = (err, _instance, info) => {
  logError(`vue.${info}`, err)
  const message = describeError(err)
  if (message === reported) return
  reported = message
  useToasts().error('页面渲染出错', message)
}

app.use(router).mount('#app')
