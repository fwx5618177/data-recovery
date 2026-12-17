import { KeyRound, Settings } from 'lucide-react'
import { Alert, Button } from '../ui'
import type { Locale } from '../catalog'

function getElevationHint(platform: string, locale: Locale): string {
  if (locale === 'en') {
    if (platform === 'darwin') {
      return 'Disk images work in file mode. Full Disk Access is separate from administrator mode, which is needed for raw disks.'
    }
    if (platform === 'linux') {
      return 'Restart with sudo or add your user to the disk group to read raw block devices.'
    }
    return 'Please relaunch as Administrator (UAC) to scan raw physical disks. Disk image files work without elevation.'
  }
  switch (platform) {
    case 'darwin':
      return '镜像可直接扫描。读取物理盘时再以管理员身份重启。系统设置中的“完全磁盘访问权限”与管理员模式相互独立。'
    case 'linux':
      return '如需扫描真实物理盘，请点击右侧按钮提权，或使用 sudo / 加入 disk 组；扫描 .img 镜像文件无需 root 权限。'
    default:
      return '如需读取磁盘原始扇区，请点击右侧按钮通过 UAC 以管理员身份重启；扫描 .img 镜像文件无需管理员权限。'
  }
}

type Props = {
  locale: Locale
  platform: string
  isRequestingElevation?: boolean
  onRequestElevation: () => void
  onOpenPermissionSettings: () => void
}

export function DiskAccessNotice({
  locale,
  platform,
  isRequestingElevation,
  onRequestElevation,
  onOpenPermissionSettings,
}: Props) {
  const en = locale === 'en'
  const mac = platform === 'darwin'
  return (
    <Alert
      color={mac ? 'info' : 'warning'}
      size="small"
      animation={false}
      style={{ marginBottom: 12 }}
      title={
        mac
          ? en
            ? 'File mode'
            : '文件模式'
          : en
            ? 'Administrator access for raw disks'
            : '读取物理盘需要管理员权限'
      }
      action={
        <div className="banner__actions">
          <Button
            size="small"
            variant={mac ? 'outline' : 'solid'}
            onClick={onRequestElevation}
            disabled={isRequestingElevation}
            loading={isRequestingElevation}
            loadingText={en ? 'Authorizing…' : '正在请求授权…'}
            startIcon={<KeyRound size={12} />}
          >
            {en ? 'Authorize & Relaunch' : '以管理员身份重启'}
          </Button>
          {mac && (
            <Button
              size="small"
              onClick={onOpenPermissionSettings}
              startIcon={<Settings size={12} />}
            >
              {en ? 'Full Disk Access' : '完全磁盘访问设置'}
            </Button>
          )}
        </div>
      }
    >
      {getElevationHint(platform, locale)}
    </Alert>
  )
}
