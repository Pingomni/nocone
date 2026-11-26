import { QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import App from './App'
import { ApiError } from './lib/api'
import '@fontsource-variable/inter'
import '@fontsource/roboto-mono/latin-400.css'
import './index.css'
import { applyTheme, initialTheme } from './theme'
import { loadBrand } from './lib/brand'
import { watchInstall } from './lib/install'
import { watchErrors } from './lib/errors'
import { ErrorBoundary } from './components/ErrorBoundary'

applyTheme(initialTheme())
watchInstall()
watchErrors()
const queryClient: QueryClient = new QueryClient({
  // A session that ended while the app was open returns to the sign-in screen.
  queryCache: new QueryCache({
    onError: error => {
      if (error instanceof ApiError && error.status === 401) queryClient.setQueryData(['me'], null)
    },
  }),
  defaultOptions: {
    queries: { retry: (failures, error) => !(error instanceof ApiError && error.status < 500) && failures < 2 },
  },
})

// The brand is read first, so the first paint already has the installation's name and colours.
await loadBrand()
createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <ErrorBoundary bare><App /></ErrorBoundary>
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
)

// Lets the app be installed, and shows a plain page when the server can't be reached.
if ('serviceWorker' in navigator && import.meta.env.PROD) {
  navigator.serviceWorker.register('/sw.js').catch(() => { /* the app works without it */ })
}
