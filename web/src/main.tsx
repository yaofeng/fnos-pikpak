import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { HashRouter, Route, Routes } from 'react-router-dom'
import App from './App'
import { enableMacDesktopChrome } from './titlebar'
import './index.css'

// macOS desktop hides the native title bar (Wails MacTitleBarHiddenInsetUnified):
// the shell reserves the top-left corner for the traffic lights and marks its
// own drag regions. Windows keeps the system title bar and skips both.
enableMacDesktopChrome()

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <HashRouter>
      <Routes>
        <Route path="*" element={<App />} />
      </Routes>
    </HashRouter>
  </StrictMode>,
)
