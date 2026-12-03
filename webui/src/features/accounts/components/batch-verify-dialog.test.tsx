import { describe, expect, it, vi } from 'vitest'
import { render } from 'vitest-browser-react'
import { BatchVerifyDialog, type VerifyResult } from './batch-verify-dialog'

describe('BatchVerifyDialog', () => {
  it('shows credits for succeeded accounts and allows deleting failed ones', async () => {
    const onDelete = vi.fn()
    const onDeleteFailed = vi.fn()
    const results: VerifyResult[] = [
      {
        id: 'a1',
        name: 'Account Alpha',
        status: 'success',
        tier: 'pro',
        credits: 2500,
      },
      {
        id: 'a2',
        name: 'Account Beta',
        status: 'failed',
        error: 'session expired',
      },
    ]

    const screen = await render(
      <BatchVerifyDialog
        open
        onOpenChange={() => {}}
        verifying={false}
        progress={{ current: 2, total: 2 }}
        results={results}
        onCancel={() => {}}
        onDelete={onDelete}
        onDeleteFailed={onDeleteFailed}
      />
    )

    await expect.element(screen.getByText('Account Alpha')).toBeVisible()
    await expect.element(screen.getByText('Account Beta')).toBeVisible()
    await expect.element(screen.getByText(/session expired/)).toBeVisible()

    const deleteAllBtn = screen.getByRole('button', {
      name: /Delete all failed|删除全部失败/,
    })
    await expect.element(deleteAllBtn).toBeVisible()
    await deleteAllBtn.click()
    // Clicking "Delete all failed" must require explicit confirmation first.
    expect(onDeleteFailed).not.toHaveBeenCalled()
    await expect
      .element(screen.getByRole('alertdialog'))
      .toBeVisible()
    await screen.getByRole('button', { name: /^(Delete|删除)$/ }).click()
    expect(onDeleteFailed).toHaveBeenCalledTimes(1)

    const deleteOneBtn = screen.getByRole('button', {
      name: /Delete failed account|删除该失败账号/,
    })
    await deleteOneBtn.click()
    expect(onDelete).not.toHaveBeenCalled()
    await expect
      .element(screen.getByRole('alertdialog'))
      .toBeVisible()
    await screen.getByRole('button', { name: /^(Delete|删除)$/ }).click()
    expect(onDelete).toHaveBeenCalledWith('a2')
  })

  it('hides delete controls while verification is still running', async () => {
    const onCancel = vi.fn()
    const results: VerifyResult[] = [
      { id: 'a1', name: 'Account Alpha', status: 'verifying' },
      { id: 'a2', name: 'Account Beta', status: 'failed', error: 'timeout' },
    ]

    const screen = await render(
      <BatchVerifyDialog
        open
        onOpenChange={() => {}}
        verifying
        progress={{ current: 1, total: 2 }}
        results={results}
        onCancel={onCancel}
        onDelete={vi.fn()}
        onDeleteFailed={vi.fn()}
      />
    )

    await expect.element(screen.getByText('1 / 2')).toBeVisible()
    expect(
      screen
        .getByRole('button', { name: /Delete all failed|删除全部失败/ })
        .query()
    ).toBeNull()

    const cancelBtn = screen.getByRole('button', {
      name: /Cancel verification|取消验活/,
    })
    await cancelBtn.click()
    expect(onCancel).toHaveBeenCalledTimes(1)
  })
})
