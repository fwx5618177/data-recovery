// Wails desktop bridge. Keep method and DTO signatures synchronized with appcore.

import type {
  ColdFile,
  WishContent,
  WishPlan,
  WishReview,
  WishStorage,
  WishArchive,
  WishOutcome,
} from '../wish'
import type {
  SurfaceLocations,
  SurfaceHistoryItem,
  SurfaceBatchPlan,
  SurfaceTask,
  SurfaceRequest,
  SurfaceResult,
} from '../surface'
import type { BackendSmartHealth } from '../drive-adapters'

declare global {
  interface Window {
    runtime?: {
      EventsOn: (event: string, callback: (data: any) => void) => () => void
      EventsEmit: (event: string, ...args: any[]) => void
      WindowReload?: () => void
      BrowserOpenURL?: (url: string) => void | Promise<void>
      Quit?: () => void
    }
    // v2.8.47 后端 package main → package appcore，wails 生成的命名空间
    // 也从 main 改成 appcore。这里两个都列出来 —— 老的 main 在升级期
    // 还有用户安装的版本会用到 (兼容前端代码 `?? main.App` 兜底)。
    go?: {
      appcore?: {
        App?: WailsApp
      }
      main?: {
        App?: WailsApp
      }
    }
  }
}

// =============================================================================
// 业务数据类型（与 Go 端 struct 对应；保持手动同步）
// =============================================================================

export interface DriveInfo {
  path: string
  label?: string
  size?: number
  fsType?: string
  isPhysical?: boolean
  isRemovable?: boolean
  // 其他字段在用到时再加
  [key: string]: unknown
}

export interface RecoveredFile {
  id: string
  fileName: string
  size: number
  category?: string
  extension?: string
  offset?: number
  source?: string
  isValid?: boolean
  confidence?: number
  validationMsg?: string
  sha256?: string
  [key: string]: unknown
}

export interface ScanSnapshot {
  drivePath: string
  driveLabel?: string
  files: RecoveredFile[] | null
  progress: ScanProgress
  completed: boolean
  carverResumeOffset?: number
}

export interface RecoveryTask {
  id: string
  sequence: number
  state: 'running' | 'stopping' | 'finalizing' | 'failed' | 'cancelled' | 'completed'
  evidenceDir?: string
  progress: RecoveryProgress
  records?: FileRecoveryRecord[]
  error?: string
}

export interface ScanResult {
  files?: RecoveredFile[] | null
  skippedBytes?: number
  zeroFilledBytes?: number
  gaps?: BadSector[]
}

export interface ScanProgress {
  skippedBytes?: number
  zeroFilledBytes?: number
  gaps?: BadSector[]
  phase: string
  percent: number
  bytesScanned: number
  totalBytes: number
  filesFound: number
  currentFile: string
  speed: number
  eta: string
  elapsed: string
  [key: string]: unknown
}

export interface RecoveryProgress {
  current: number
  total: number
  currentFile?: string
  bytesWritten?: number
  success?: number
  partial?: number
  failed?: number
  [key: string]: unknown
}

export interface ImageResult {
  status: 'decoded' | 'damaged' | 'unverified' | 'repaired' | 'thumbnail'
  detail: string
  method?: string
  copyPath?: string
  copySha256?: string
  copyBytes?: number
}

export interface FileRecoveryRecord {
  image?: ImageResult
  fileId: string
  fileName: string
  category?: string
  size?: number
  sizeHuman?: string
  state: 'success' | 'partial' | 'failed' | 'skipped' | string
  outputPath?: string
  sha256?: string
  message?: string
  durationMs?: number
  completedAt?: string
}

export type UpdateChannel = 'stable' | 'beta' | 'canary'
export type UpdateMode = 'off' | 'notify' | 'download' | 'silent' | 'idle'

export interface UpdatePreferences {
  channel: UpdateChannel
  mode: UpdateMode
  intervalMinutes: number
  telemetry: boolean
}

export interface UpdateStatus {
  settings: UpdatePreferences
  version: string
  product: 'desktop' | 'cli'
  deviceId: string
  bucket: number
  managed: boolean
  disabled: boolean
  rollbackAvailable: boolean
  rollbackDownload?: string
  pendingInvalid?: boolean
  pendingVersion?: string
  lastInstall?: {
    product: string
    status: 'installing' | 'installed' | 'failed' | 'rolled-back' | 'rollback-failed'
    previousVersion: string
    version: string
    time: string
  }
}

export interface UpdateAsset {
  name: string
  size: number
  downloadUrl: string
}

export interface UpdateCheckResult {
  hasUpdate: boolean
  currentVersion: string
  latestVersion: string
  channel: UpdateChannel
  required: boolean
  rollback: boolean
  reason?: string
  rollout: number
  sequence: number
  downloadPage?: string
  releaseNotes?: string
  assets: UpdateAsset[]
}

export interface StagedUpdate {
  version: string
  channel: UpdateChannel
  required: boolean
  rollback: boolean
}

export interface UpdateProgress {
  bytesDone: number
  bytesTotal: number
  speed: number
  etaSec: number
}

export interface IOSBackupInfo {
  path: string
  deviceName?: string
  iosVersion?: string
  encrypted: boolean
}

export interface AndroidBackupInfo {
  path: string
  encrypted: boolean
  version: number
  compressed: boolean
}

export interface CloudSyncRoot {
  provider: string
  path: string
  reason: string
}

export interface CloudBackupHit {
  provider: string
  kind: 'iOS-MobileSync' | 'Android-AB' | string
  path: string
  sizeBytes: number
  cloudRoot: string
  description: string
}

export interface AndroidPartition {
  name: string
  blockNode: string
  sizeBytes: number
}

export interface IOSDevice {
  udid: string
  model: string
  name: string
  iosVer: string
  trusted: boolean
}

export interface PTPDevice {
  model: string
  port: string
}

export interface MTPDevice {
  serial: string
  state: string
  model?: string
  product?: string
  transportID?: string
}

export interface DiscoveredNAS {
  kind: string
  host: string
  ip: string
  port: number
  instance: string
}

export interface BadSector {
  offset: number
  size: number
  err: string
}

export interface DetectedRAIDArray {
  uuid: string
  name?: string
  level: string
  chunkBytes: number
  raidDisks: number
  orderedPaths?: string[]
  dataOffset?: number
  members?: Array<{ path: string; role: number; devUUID?: string }>
}

export interface RAIDScanRequest {
  level: 'raid0' | 'raid1' | 'raid5' | string
  diskPaths: string[]
  stripeBytes: number
  mode: string
}

// =============================================================================
// WailsApp interface
// =============================================================================

export interface WailsApp {
  PlanWish(text: string, model: string): Promise<WishPlan>
  FindWish(plan: string, source: string, output: string, report: string): Promise<WishReview>
  CheckWishContent(
    plan: string,
    approved: string,
    source: string,
    ids: string[],
    terms: string[],
    ocr: boolean,
  ): Promise<WishContent>
  VerifyWishArchive(plan: string, parts: string[], secret: string): Promise<WishArchive>
  PrepareWishRestore(plan: string, parts: string[], parent: string): Promise<string>
  RestoreWishArchive(
    plan: string,
    parts: string[],
    destination: string,
    secret: string,
  ): Promise<string>
  InspectWishParts(
    plan: string,
    dirs: string[],
    parents: string[],
    offers: string,
    required: number,
  ): Promise<WishStorage>
  RecoverWish(
    plan: string,
    approval: string,
    source: string,
    ids: string[],
    parent: string,
  ): Promise<WishOutcome>
  InspectWish(plan: string, dirs: string[], parents: string[], offers: string): Promise<WishStorage>
  WishFiles(digest: string, page: number): Promise<ColdFile[]>
  ArchiveWish(plan: string, approval: string, secret: string): Promise<WishArchive>
  StopWish(): Promise<void>
  CheckSurfaceOutput(paths: string[], output: string): Promise<void>
  AuditSurfaceBatch(
    dir: string,
    digest: string,
  ): Promise<{
    digest: string
    pinned: boolean
    fileCount: number
    directory: string
    warnings: string[]
  }>
  StopSurfaceAudit(): Promise<void>
  VerifySurfaceImport(
    id: string,
  ): Promise<{ intact: boolean; pinned: boolean; checkedFiles: number }>
  // ---- 启动 / 系统 ----
  GetAppVersion(): string | Promise<string>
  IsAdmin(): boolean | Promise<boolean>
  Platform(): string | Promise<string>
  RequestAdminElevation?(): Promise<void>
  OpenDiskPermissionSettings?(): Promise<void>

  // ---- 只读扫盘与定级 ----
  SurfaceReportLocations(): Promise<SurfaceLocations>
  ListSurfaceHistory(parent: string): Promise<SurfaceHistoryItem[]>
  OpenArchivedSurfaceImport(dir: string, pin: string, pdf: boolean): Promise<void>
  ExportSurfaceScreenshots(path: string, output: string, pdf: boolean): Promise<string>
  StartSurfaceTask(request: SurfaceRequest): Promise<SurfaceTask | null>
  ListSurfaceCaptureWindows(): Promise<
    { tool: 'HDTune' | 'Victoria'; processId: number; title: string; startedUTC: string }[]
  >
  PreviewSurfaceCapture(
    tool: string,
    pid: number,
    count: number,
    interval: number,
    output: string,
    log: string,
    waitLogSeconds: number,
    finalFrame: boolean,
    pdf: boolean,
  ): Promise<{
    approval: string
    plan: {
      title: string
      executable: string
      executableSHA256: string
      signature: string
      output: string
      importOutput: string
      log?: string
      logSHA256?: string
      waitLogSeconds?: number
      finalFrame?: boolean
      fileVersion?: string
      processId: number
      captureCount: number
      startedUTC: string
      intervalSeconds: number
      pdf: boolean
    }
  }>
  StartSurfaceCapture(approval: string): Promise<SurfaceTask>
  StartSurfaceImport(output: string, pdf: boolean): Promise<SurfaceTask | null>
  OpenSurfaceReport(id: string, pdf: boolean): Promise<void>
  PauseSurfaceTask(id: string, pause: boolean): Promise<void>
  StopSurfaceTask(id: string): Promise<void>
  GetSurfaceTask(): Promise<SurfaceTask | null>
  LoadSurfaceBatchPlan(dir: string): Promise<SurfaceBatchPlan>
  LoadSurfaceCheckpoint(path: string): Promise<SurfaceRequest>
  ExportSurfaceReport(path: string, output: string, pdf: boolean): Promise<string>
  LoadSurfaceReport(path: string): Promise<SurfaceResult>
  QueryDiskHealth(path: string): Promise<BackendSmartHealth>
  SelectDirectory(title: string): Promise<string>
  SelectFile(title: string, name: string, filter: string): Promise<string>
  ShowInFolder(path: string): Promise<void>

  // ---- 扫描 ----
  GetDrives(): Promise<DriveInfo[]>
  StartScan(drivePath: string, mode: string): Promise<void>
  StopScan(): void | Promise<void>
  GetScanResults(): Promise<ScanResult>
  LoadLastSession(): Promise<ScanSnapshot | null>
  RestoreLastSession(): Promise<ScanSnapshot>
  ResumeLastScan(): Promise<void>
  DiscardSession(): Promise<void>
  StartScanWithOptions(path: string, mode: string, includeDeletedPartitions: boolean): Promise<void>
  StartRecoveryTask(ids: string[], out: string, sameDisk: boolean, exif: boolean): Promise<string>
  GetRecoveryTask(id: string): Promise<RecoveryTask | null>
  StopRecoveryTask(id: string): Promise<void>
  StopAndroidBackupScan(): Promise<void>
  StopIOSBackupScan(): Promise<void>
  CancelDiskDump(): Promise<void>
  GetFreeSpace(path: string): Promise<{ available: number; total: number }>
  ValidateOutputDir(path: string): Promise<string>
  SelectOutputDir(): Promise<string>
  SelectImageFile(): Promise<string>
  OpenFolder(path: string): Promise<void>
  ExportRecoveryReport(path: string): Promise<string>
  IsSystemDrive(path: string): Promise<boolean>
  UnlockBitLockerAndScan(path: string, offset: string, key: string, mode: string): Promise<void>
  UnlockBitLockerWithMemoryImage(
    path: string,
    offset: string,
    memory: string,
    mode: string,
  ): Promise<void>
  GetBadSectors(): Promise<BadSector[]>
  PreviewImage(fileID: string): Promise<{ jpeg: string; embedded: boolean; method?: string }>
  RepairImage(path: string, dir: string): Promise<ImageResult>
  ReadFilePreview(fileID: string, maxBytes: number): Promise<Uint8Array | string>

  // ---- 加密卷 & RAID ----
  UnlockVeraCryptAutoAndScan(
    drivePath: string,
    offsetHex: string,
    password: string,
    mode: string,
  ): Promise<void>
  UnlockVeraCryptAndScan(
    drivePath: string,
    offsetHex: string,
    password: string,
    mode: string,
  ): Promise<void>
  UnlockVeraCryptAndScanWithPIM(
    drivePath: string,
    offsetHex: string,
    password: string,
    pim: number,
    mode: string,
  ): Promise<void>
  UnlockVeraCryptSystemEncryptionAndScan(
    drivePath: string,
    offsetHex: string,
    password: string,
    pim: number,
    mode: string,
  ): Promise<void>
  UnlockLUKSAndScan(
    drivePath: string,
    offsetHex: string,
    password: string,
    mode: string,
  ): Promise<void>
  UnlockFileVaultVolume(
    drivePath: string,
    volumeUUID: string,
    password: string,
    salt: number[],
    iter: number,
  ): Promise<void>
  DetectRAIDArrays(diskPaths?: string[]): Promise<DetectedRAIDArray[]>
  StartRAIDScan(req: RAIDScanRequest): Promise<void>

  // ---- 恢复 ----
  StartRecovery(fileIDs: string[], outputDir: string): Promise<void>
  StartRecoveryWithOptions(
    fileIDs: string[],
    outputDir: string,
    allowSameDisk: boolean,
    archiveByExifDate: boolean,
  ): Promise<void>
  RetryFailedRecovery(outputDir: string): Promise<void>
  GetLastRecoveryRecords(): Promise<FileRecoveryRecord[]>

  // ---- 更新 ----
  CheckForUpdate(): Promise<UpdateCheckResult>
  DownloadUpdate(
    version: string,
    assetURL: string,
    assetName: string,
    assetSize: number,
  ): Promise<void>
  ApplyPendingUpdate(): Promise<void>
  GetPendingUpdate(): Promise<StagedUpdate | null>
  GetUpdatePauseReason?(): Promise<'mac-location' | 'elevated' | ''>
  GetUpdateStatus(): Promise<UpdateStatus>
  SetUpdateSettings(preferences: UpdatePreferences): Promise<void>
  ConfirmUpdateHealth(): Promise<void>
  ApplyIdleUpdate(): Promise<void>
  RollbackUpdate(): Promise<void>
  CancelPendingUpdate(): Promise<void>

  // ---- 移动端 / 备份 ----
  DiscoverIOSBackups(): Promise<IOSBackupInfo[]>
  StartIOSBackupScan(backupPath: string, password: string): Promise<void>
  StopIOSBackupScan(): Promise<void>
  SelectAndroidBackup(): Promise<string>
  InspectAndroidBackup(path: string): Promise<AndroidBackupInfo>
  StartAndroidBackupScan(path: string, password: string): Promise<void>
  StopAndroidBackupScan(): Promise<void>
  BackupInstallCommand(sourceDir: string, destDir: string, hourOfDay: number): Promise<string>
  ScheduleBackup(sourceDir: string, destDir: string, hourOfDay: number): Promise<void>
  UnscheduleBackup(): Promise<void>
  MTPCheck(): Promise<{ available: boolean; version?: string; installURL?: string }>
  MTPListDevices(): Promise<MTPDevice[]>
  MTPPullDirectoryAndScan(serial: string, src: string, dst: string, mode: string): Promise<void>
  AndroidIsRooted(serial: string): Promise<boolean>
  AndroidListPartitions(serial: string): Promise<AndroidPartition[]>
  AndroidDumpPartitionAndScan(
    serial: string,
    blockNode: string,
    outImg: string,
    mode: string,
  ): Promise<void>
  PTPCheck(): Promise<{ available: boolean; version?: string }>
  PTPListDevices(): Promise<PTPDevice[]>
  PTPPullAllAndScan(port: string, destDir: string, mode: string): Promise<void>
  IOSDirectCheck(): Promise<{ available: boolean }>
  IOSListDevices(): Promise<IOSDevice[]>
  IOSPair(udid: string): Promise<void>
  IOSTriggerBackupAndScan(udid: string, destDir: string, password: string): Promise<void>

  // ---- 云端 ----
  DiscoverCloudSyncRoots(): Promise<CloudSyncRoot[]>
  ScanCloudForBackups(): Promise<CloudBackupHit[]>

  // ---- NAS ----
  DiscoverNASServices(timeoutSec: number): Promise<DiscoveredNAS[]>
  SMBListShares(
    host: string,
    port: number,
    user: string,
    password: string,
    domain: string,
  ): Promise<string[]>
  NFSListExports(host: string, mountPort: number): Promise<string[]>
  FindMountedRemoteImages(): Promise<string[]>
  StartSMBScan(req: Record<string, unknown>): Promise<void>
  StartNFSScan(req: Record<string, unknown>): Promise<void>
  StopNASScan(): Promise<void>

  // ---- 镜像 / 取消 ----
  DumpDisk(srcDevicePath: string, dstImagePath: string): Promise<void>
  CancelAndroidDump(): Promise<void>
  CancelMTPPull(): Promise<void>
  CancelIOSBackup(): Promise<void>
  CancelPTPPull(): Promise<void>
  CancelDiskDump(): Promise<void>

  GetEncryptedReaderCacheStats(): Promise<unknown>
  ListShadowCopies(): Promise<unknown[]>
  ScanEncryptedVolumes(path: string): Promise<unknown[]>
  ConfirmExit(): Promise<void>
  MinimizeWindow(): Promise<void>
}

export {}
