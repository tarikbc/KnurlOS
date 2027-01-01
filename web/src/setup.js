// The first setup: the code from the installer, then the owner.
import {call} from './api.js'
import {back, codeField, field, form, note, passwordField, problem} from './form.js'
import {show, steps, t} from './ui.js'

// codeScreen asks for the code. bad is a problem that the next screen found.
export function codeScreen(panel, way, bad) {
  const send = async ({code}) => {
    if (!code) return {field: 'code', text: t('setup.code.missing')}
    const answer = await call('/api/setup/check', {code})
    if (answer.data.error == 'owner_exists') return panel.hasOwner()
    if (!answer.ok) return problem(answer)
    panel.code = code
    panel.open('you')
  }
  const body = form(t('setup.code.key'), [codeField(t('setup.code.label'), panel.code), note(t('setup.code.hint'))], send)
  show({top: steps(1, 2), title: t('setup.code.title'), body}, way)
  if (bad) body.fail(bad)
}

export function youScreen(panel, way) {
  const name = field('name', t('setup.you.name'), {value: panel.name, autocomplete: 'username', maxLength: 200})
  const input = name.querySelector('input')
  const hint = note(t('setup.you.hint'))
  hint.id = 'username-hint'
  input.setAttribute('aria-describedby', hint.id)
  name.oninput = () => { panel.name = input.value }
  input.onblur = () => { input.value = panel.name = input.value.trim().toLowerCase() }
  const send = async ({name, password}) => {
    if (!name) return {field: 'name', text: t('setup.you.noname')}
    if (/\s/u.test(name)) return {field: 'name', text: t('setup.you.space')}
    if ([...password].length < 8) return {field: 'password', text: t('setup.you.short')}
    const answer = await call('/api/setup', {code: panel.code, name, password})
    if (answer.ok) return panel.enter({...answer.data, diskSetup: true})
    if (answer.data.error == 'owner_exists') return panel.hasOwner()
    const bad = problem(answer)
    if (bad.field != 'code') return bad
    panel.back(bad)
  }
  const body = form(t('setup.you.key'), [name, hint, passwordField('password', t('setup.you.password'), 'new-password')], send,
    [back(() => panel.back())])
  show({top: steps(2, 2), title: t('setup.you.title'), lead: t('setup.you.lead'), body}, way)
}
