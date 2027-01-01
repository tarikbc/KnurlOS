// The start of the panel. It asks the server who is there and shows the screen for it.
import {forgetValues, lastValues} from './phone.js'
import {lostScreen as offline} from './home.js'
import {h} from './ui.js'
import {call} from './api.js'
import {lost, problem} from './form.js'
import * as frame from './frame.js'
import {codeScreen, youScreen} from './setup.js'
import {forgotScreen, lostScreen, signInScreen} from './signin.js'
import {t} from './ui.js'

let state = null    // the last answer of the server: {setup: true}, {person: {name, role}} or {person: null}
let isLost = false  // the screen says that there is no answer
let changes = 0     // an old answer must not win over a new state

const same = (a, b) => a && !a.setup == !b.setup && a.person?.name == b.person?.name

// draw shows the screen for the state. The back key of the browser goes from a
// second screen (`view`) to the first one.
function draw(way = '', extra) {
  const view = history.state?.view
  isLost = false
  if (state.person) return frame.enter(state.person, panel)
  frame.leave()
  forgetValues()
  if (state.setup) {
    if (view == 'you' && panel.code) youScreen(panel, way)
    else codeScreen(panel, way, extra)
  } else if (view == 'forgot') forgotScreen(panel, way)
  else signInScreen(panel, way, extra)
}

// panel is what the screens can do.
const panel = {
  code: '', name: '', // what the owner typed in the setup
  cameIn: true,       // the page came for the person who is here now, so nobody signed in after it

  open(view) {
    history.pushState({view}, '')
    draw('forward')
  },

  // back goes to the first screen. bad is a problem to show there.
  back(bad) {
    panel.bad = bad
    history.back()
  },

  // enter takes a new state from the server.
  enter(next, way = 'forward', extra) {
    changes++
    state = next
    panel.cameIn = false
    panel.code = panel.name = ''
    history.replaceState(null, '')
    draw(way, extra)
  },

  async signOut() {
    const answer = await call('/api/signout', {})
    if (!answer.ok) return problem(answer)
    panel.enter({person: null}, 'backward')
  },

  // out: this session ended on another device.
  out: () => panel.enter({person: null}, 'backward'),

  // hasOwner: another device was faster in the setup.
  hasOwner() {
    panel.enter({person: null}, 'forward', t('setup.owner_exists'))
  },

  // fail shows that there is no answer, in place of a screen that may be wrong now.
  fail(answer) {
    const why = lost(answer) ?? {title: t('gate.down.title'), lead: problem(answer).text ?? t('error.other')}
    const saved = !answer.status && lastValues()
    if (saved) {
      const page = offline({...saved, why}, async () => { await panel.refresh(); return !isLost })
      document.querySelector('#app').replaceChildren(h('main', {class: 'screen at-home'}, page))
      document.title = why.title + ' | KnurlOS'
    } else lostScreen(panel, why, isLost)
    isLost = true
  },

  async refresh() {
    const before = changes, answer = await call('/api/state')
    if (before != changes) return
    if (!answer.ok) {
      // A person who types keeps the form. It shows the problem when they send it.
      if (!state || isLost) panel.fail(answer)
    } else if (isLost || !same(state, answer.data)) {
      if (state) panel.cameIn = false
      state = answer.data
      draw()
    }
  },
}

addEventListener('popstate', () => {
  const bad = panel.bad
  panel.bad = null
  if (state && !isLost) draw('backward', bad)
})
// The page was away: the phone was locked, or it comes back with the back key.
// With a person inside, the frame asks by itself.
const again = () => !state?.person && panel.refresh()
document.addEventListener('visibilitychange', () => document.visibilityState == 'visible' && again())
addEventListener('pageshow', event => event.persisted && again())
addEventListener('online', () => isLost && panel.refresh())

// After a reload the code is gone, so the setup starts at its first screen.
if (history.state?.view == 'you') history.replaceState(null, '')
panel.refresh()
