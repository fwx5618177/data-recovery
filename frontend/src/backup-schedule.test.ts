import { afterEach, describe, expect, it, vi } from 'vitest'
import { executeDirectAction, type ToolActionContext, type ToolDialogConfig } from './tool-actions'

vi.mock('./toast', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

function fixture() {
  const app = {
    BackupInstallCommand: vi.fn(async () => 'preview'),
    ScheduleBackup: vi.fn(async () => undefined),
    UnscheduleBackup: vi.fn(async () => undefined),
  }
  const dialog = vi.fn<(value: ToolDialogConfig) => void>()
  const ctx: ToolActionContext = {
    wailsApp: app,
    outputDir: '',
    drivePath: '',
    onOpenImage: vi.fn(),
    onDuplicateGroups: vi.fn(),
    onToolDialog: dialog,
    onShowOnboarding: vi.fn(),
  }
  return { app, ctx, dialog }
}

const values = { src: "/local/It's 100% literal", dst: '/backup/资料', hour: '02' }

describe('backup schedule confirmation', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('previews the exact paths and requires an explicit confirmation', async () => {
    const { app, ctx, dialog } = fixture()
    const confirm = vi.fn().mockReturnValueOnce(false).mockReturnValueOnce(true)
    vi.stubGlobal('confirm', confirm)
    await executeDirectAction('schedule-backup', ctx)
    const { onSubmit } = dialog.mock.calls[0][0]
    await expect(onSubmit(values)).rejects.toThrow('未确认安装')
    expect(app.BackupInstallCommand).toHaveBeenCalledWith(values.src, values.dst, 2)
    expect(app.ScheduleBackup).not.toHaveBeenCalled()
    for (const phrase of [values.src, values.dst, '02:00', '保留目标中的其他文件']) {
      expect(confirm.mock.calls[0][0]).toContain(phrase)
    }
    await onSubmit(values)
    expect(app.ScheduleBackup).toHaveBeenCalledTimes(1)
    expect(app.ScheduleBackup).toHaveBeenCalledWith(values.src, values.dst, 2)
  })

  it('refuses fractional hours, invalid previews and missing IPC methods', async () => {
    const { app, ctx, dialog } = fixture()
    vi.stubGlobal('confirm', () => true)
    await executeDirectAction('schedule-backup', ctx)
    const { onSubmit } = dialog.mock.calls[0][0]
    for (const hour of ['3.5', '2suffix', '', '-1', '24']) {
      await expect(onSubmit({ ...values, hour })).rejects.toThrow('整数')
    }
    app.BackupInstallCommand.mockRejectedValueOnce(new Error('目录重叠'))
    await expect(onSubmit(values)).rejects.toThrow('目录重叠')
    expect(app.ScheduleBackup).not.toHaveBeenCalled()
    ctx.wailsApp = {}
    await executeDirectAction('schedule-backup', ctx)
    await expect(dialog.mock.calls[1][0].onSubmit(values)).rejects.toThrow('不支持')
  })

  it('does not remove a task when the operator cancels', async () => {
    const { app, ctx } = fixture()
    vi.stubGlobal('confirm', vi.fn().mockReturnValueOnce(false).mockReturnValueOnce(true))
    await executeDirectAction('unschedule-backup', ctx)
    expect(app.UnscheduleBackup).not.toHaveBeenCalled()
    await executeDirectAction('unschedule-backup', ctx)
    expect(app.UnscheduleBackup).toHaveBeenCalledTimes(1)
  })
})
