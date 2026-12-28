import { ConfirmDialog, Notice } from '@aurimasniekis/ts-x-ui'
import { useSession } from '@aurimasniekis/ts-x-ui/auth'
import { UserDialog, UsersPage, useUserActions, type User } from '@aurimasniekis/ts-x-ui/users'
import { createFileRoute } from '@tanstack/react-router'
import { useState } from 'react'

export const Route = createFileRoute('/_app/settings/users')({ component: Users })

// The server revokes API tokens for good when an account is disabled and when
// its password or second factor is reset, and the library's texts do not say
// so. Once ts-x-ui lets an application set these texts, this can go back to a
// plain <UsersPage>.
function Users() {
  const me = useSession()?.user?.id
  const { setDisabled, resetTwoFactor } = useUserActions()
  const [asked, setAsked] = useState<{ kind: 'disable' | 'two-factor'; user: User }>()
  const name = asked ? asked.user.display_name || asked.user.username : ''
  const close = (open: boolean) => !open && setAsked(undefined)
  // By the label of the library's action: it has no other name.
  const questions: Record<string, 'disable' | 'two-factor'> = { Disable: 'disable', 'Turn off two-factor': 'two-factor' }

  return (
    <>
      <UsersPage
        auditPath="/settings/audit"
        // The library decides who gets which action; only the question changes.
        rowActions={(user, own) =>
          own.map((action) => {
            const kind = questions[action.label]
            return kind ? { ...action, onSelect: () => setAsked({ kind, user }) } : action
          })
        }
        renderDialog={(dialog) => (
          <UserDialog {...dialog}>
            {dialog.user && dialog.user.data.id !== me && (
              <Notice tone="warning">A new password, or turning off “May sign in”, revokes this account’s API tokens. They stop working for good.</Notice>
            )}
          </UserDialog>
        )}
      />
      <ConfirmDialog
        open={asked?.kind === 'disable'}
        onOpenChange={close}
        title={`Disable ${name}?`}
        description="They are signed out and their API tokens stop working for good. The webhooks they added are turned off. After you enable the account again, they need new tokens, and the webhooks stay off until somebody turns them on."
        confirmLabel="Disable"
        onConfirm={() => setDisabled.mutateAsync({ id: asked!.user.id, disabled: true })}
      />
      <ConfirmDialog
        open={asked?.kind === 'two-factor'}
        onOpenChange={close}
        tone="danger"
        title={`Turn off two-factor authentication of ${name}?`}
        description="For somebody who lost their device and recovery codes. Make sure it is really them who asks: the password alone signs in afterwards. They are signed out and their API tokens stop working for good."
        confirmLabel="Turn off"
        onConfirm={() => resetTwoFactor.mutateAsync(asked!.user)}
      />
    </>
  )
}
