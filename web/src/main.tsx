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

applyTheme(initialTheme())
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

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <App />
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
)
