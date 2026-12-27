import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import '../src/index.css'
import '../src/workspace.css'
import '../src/layout.css'
import { WelcomePage } from '../src/pages/WelcomePage'
import { I18nProvider } from '../src/lib/i18n'

function Offline() {
  const [dark, toggle] = useState(false)
  return (
    <WelcomePage
      demo
      brandName="ShareFUN"
      brandSubtitle=""
      dark={dark}
      authenticated={false}
      setupRequired={false}
      onToggleTheme={() => {
        document.documentElement.dataset.theme = dark ? 'light' : 'dark'
        document.documentElement.classList.toggle('dark', !dark)
        toggle(!dark)
      }}
      onPrimaryAction={() => {}}
    />
  )
}
createRoot(document.getElementById('root')!).render(
  <I18nProvider>
    <Offline />
  </I18nProvider>,
)
