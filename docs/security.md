---
editLink: false
---

<!--@include: ../SECURITY.md-->

## E-mail addresses

With single sign-on and `provisioning: jit`, the server stores the e-mail address
of each account it creates, when the sign-in provider says it has verified it.
It is kept so that an application has a proven address to write to the person:
the account tables of go-x `auth/sqlusers` have a place for it.

Nothing in the template uses the address yet. The API does not show it, nothing
is sent to it, and no account is found or linked by it. It is stored when the
account is created and not updated later. Deleting the account removes it, but
copies of the database made before still have it. Accounts made in any other
way have no address.
