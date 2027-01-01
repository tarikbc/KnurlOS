// No recovery answer is stored on the page with the challenge. The server
// generates the new key and verifies one random group against the live plan.
import {field, form, note, passwordField} from '../form.js'
import {h, t} from '../ui.js'
import {validGroup} from '../unlock.js'
import {key, notice, plate} from './parts.js'

export const panelPassword = v => [
  h('input', {name: 'username', autocomplete: 'username', hidden: true, value: v.panel.person.name}),
  passwordField('password', t('setup.you.password'), 'current-password'),
]
const diskPassword = (name, label) => passwordField(name, label, 'off')
const groupField = n => field('group', t('store.group', {n}), {type: 'password', autocomplete: 'off',
  inputMode: 'numeric', maxLength: 6, 'data-group': n})

// Fields and form data have no reason to retain a password after submit.
// Inputs without a value never reach the owner check.
export function privateForm(label, fields, send) {
  const e = form(label, fields, typed => {
    for (const input of e.querySelectorAll('input:not([hidden])')) input.value = ''
    for (const name of ['secret', 'next']) {
      if (!(name in typed)) continue
      if (!typed[name]) return {field: name, text: t('unlock.needPass')}
      if (new TextEncoder().encode(typed[name]).length > 1024) return {field: name, text: t('unlock.long')}
    }
    if ('repeat' in typed && typed.repeat !== (typed.next ?? typed.secret)) return {field: 'repeat', text: t('store.mismatch')}
    if ('repeat' in typed && new TextEncoder().encode(typed.repeat).length < 12) return {field: 'repeat', text: t('store.short')}
    if ('password' in typed && !typed.password) return {field: 'password', text: t('signin.nopassword')}
    const result = send(typed)
    for (const name in typed) typed[name] = ''
    return result
  })
  e.autocomplete = 'off'
  return e
}

export function currentPass(label, send) {
  return privateForm(label, [diskPassword('secret', t('store.current'))], ({secret}) => send(secret))
}

function paper(v, groups, next) {
  if (groups?.length != 8 || !groups.every(validGroup)) return v.fail('invalid_group')
  const numbers = h('div', {class: 'paper'}, groups.map((g, i) => h('span', {}, h('i', {}, i + 1), h('b', {}, g))))
  groups.fill('')
  v.show(next ? t('store.write') : t('store.currentKey'), t('store.safe'), numbers, [
    notice(t('store.both')), v.draft?.intent.action == 'recovery' && note(t('store.bothPapers')),
    key(next ? t('store.prove') : t('store.hide'), next || v.scan),
  ])
}

function challenge(v, index) {
  const check = privateForm(t('store.checkGroup'), [groupField(index)], async ({group}) => {
    const bad = {field: 'group', text: t('unlock.group', {n: index})}
    if (!validGroup(group)) return bad
    const answer = await v.request('paper/check', {id: v.draft.id, group}, ['invalid_group'])
    if (answer?.ok && answer.data.checked) v.review()
    else if (answer) return bad
  })
  v.show(t('store.group', {n: index}), t('store.find'), plate(v.draft.disks), [note(t('store.mistake')), check])
}

export function credentials(v) {
  const d = v.draft, action = d.intent.action
  const create = ['create', 'migrate'].includes(action), change = action == 'passphrase', issue = create || action == 'recovery'
  const fields = [diskPassword('secret', t(create ? 'unlock.passphrase' : 'store.current'))]
  if (change) fields.push(diskPassword('next', t('store.newPass')))
  if (create || change) fields.push(diskPassword('repeat', t('store.repeat')), note(t('store.phraseHint')))
  const enter = privateForm(issue ? t('store.show') : t('store.review'), fields, async ({secret, next}) => {
    d.secret = secret
    d.next = next
    if (!issue) return v.review()
    const answer = await v.request('paper', {id: d.id})
    if (!answer) return
    const {groups, index} = answer.data
    if (!Number.isInteger(index) || index < 1 || index > 8) return v.fail('invalid_group')
    paper(v, groups, () => challenge(v, index))
  })
  v.show(create ? t('store.choosePass') : t(`store.action.${action}`), t('store.separate'), plate(d.disks), [
    change && note(t('store.changePass')), issue && note(t('store.safe')), enter,
  ])
}

export function existingPaper(v, action, disks) {
  const test = action == 'testpaper', index = 1 + crypto.getRandomValues(new Uint8Array(1))[0] % 8
  const enter = privateForm(t(`store.action.${action}`), [
    panelPassword(v), diskPassword('secret', t('store.current')), test && groupField(index),
  ], async ({password, secret, group}) => {
    const bad = {field: 'group', text: t('unlock.group', {n: index})}
    if (test && !validGroup(group)) return bad
    const answer = await v.request(action, {password, secret, ...(test && {index, group})}, ['invalid_group', 'signin_wrong'])
    if (!answer) return
    if (!answer.ok) return answer.data.error == 'signin_wrong' ? {field: 'password', text: t('error.password_wrong')} : bad
    if (test) v.show(t('store.matches', {n: index}), t('store.manual'), plate(disks), key(t('store.done'), v.scan))
    else {
      v.expire(60000)
      paper(v, answer.data.groups)
    }
  })
  v.show(t(`store.action.${action}`), test ? t('store.find') : t('store.private'), plate(disks), enter)
}

// A partial rotation needs the original passphrase and the exact replacement.
// No new paper is issued. The owner enters both credentials again.
export function resumeCredentials(v, action, disks, review) {
  const paper = action == 'recovery'
  const enter = privateForm(t('store.review'), [
    diskPassword('secret', t('store.originalPass')),
    paper ? [field('paper', t('store.replacementPaper'), {type: 'password', autocomplete: 'off', inputMode: 'numeric'}),
      note(t('store.allGroups'))] : [diskPassword('next', t('store.replacementPass')), diskPassword('repeat', t('store.repeat'))],
  ], ({secret, next, paper: digits}) => {
    if (paper) {
      next = digits.replace(/[ -]/g, '')
      for (let i = 0; i < 8; i++) {
        if (!validGroup(next.slice(i * 6, i * 6 + 6))) return {field: 'paper', text: t('unlock.group', {n: i + 1})}
      }
      if (next.length != 48) return {field: 'paper', text: t('store.allGroups')}
    }
    review({secret, next})
  })
  v.show(t('store.finishKey'), t('store.resumeHint'), plate(disks), [notice(t('store.bothPapers')), enter])
}
