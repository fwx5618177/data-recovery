import {
  Checkbox,
  Button,
  ErrorAlert,
  ModalRoot,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
  Textarea,
  Input,
  Select,
  SelectItem,
} from '../ui'
import { useRef, useState } from 'react'
import {
  ArrowRight,
  Check,
  FileSearch,
  FolderOpen,
  Plus,
  ShieldCheck,
  Sparkles,
  X,
} from 'lucide-react'
import { formatDriveLabel, type BackendDrive } from '../drive-adapters'
import { formatSize } from '../formatters'
import type { WailsApp } from '../types/wails'
import {
  acceptedIDs,
  contentTerms,
  type WishContent,
  validPassword,
  type ColdFile,
  type FileOption,
  type WishReview,
  type WishPlan,
  type WishStorage,
} from '../wish'
import './wish.css'

type Props = {
  app: WailsApp
  drives: BackendDrive[]
  en: boolean
  busy: boolean
  close: () => void
  surface: () => void
}

function CandidateList({
  label,
  total,
  rows,
  ids,
  toggle,
}: {
  label: string
  total: number
  rows: FileOption[] | null
  ids: string[]
  toggle?: (id: string) => void
}) {
  if (!rows?.length) return null
  return (
    <section>
      <h3>
        {label} · {rows.length} / {total}
      </h3>
      <div className="wish-list">
        {rows.map((file) => {
          const details = (
            <span>
              <b>{file.name}</b> · {formatSize(file.size)} · {file.source}
              <small>
                {file.originalPath} · {file.id}
                {file.createdTime && ' · ' + file.createdTime.slice(0, 10)}
              </small>
              <small>{file.reasons?.join(' · ')}</small>
              {!!file.missing?.length && (
                <small className="wish-warning">{file.missing.join(' · ')}</small>
              )}
            </span>
          )
          return toggle ? (
            <Checkbox
              key={file.id}
              checked={ids.includes(file.id)}
              onChange={() => toggle(file.id)}
            >
              {details}
            </Checkbox>
          ) : (
            <div key={file.id}>{details}</div>
          )
        })}
      </div>
    </section>
  )
}

function Inventory({ review, en }: { review: WishStorage; en: boolean }) {
  const inv = review.inventory
  return (
    <>
      <div className="wish-stats">
        <span>
          {en ? 'Selected' : '所选数据'}
          <b>{formatSize(inv.bytes)}</b>
          {inv.files} {en ? 'files' : '个文件'}
        </span>
        <span>
          {en ? 'Cold candidates' : '冷数据候选'}
          <b>{formatSize(inv.coldBytes)}</b>
          {inv.coldFiles} {en ? 'files' : '个文件'}
        </span>
        <span>
          {en ? 'Skipped' : '已跳过'}
          <b>{inv.skipped}</b>
          {en ? 'entries' : '项'}
        </span>
      </div>
      <p>
        {en
          ? 'Last access estimate · recent / cold / unknown'
          : '按最后访问时间估计 · 近期 / 冷数据 / 未知'}
        　{inv.access.recentFiles} / {inv.access.coldFiles} / {inv.access.unknownFiles}
      </p>
      {inv.volumes.map((v) => (
        <p key={v.directory}>
          {v.directory}　{v.cloudHint} · {en ? 'Free' : '可用'} {formatSize(v.availableBytes)} /{' '}
          {formatSize(v.totalBytes)}
        </p>
      ))}
      {review.load?.map((v) => (
        <p key={v.directory}>
          {v.directory} · {v.device} {v.interface}　
          {v.available ? (
            <>
              {v.intervalMs} ms　{v.readBps != null && 'R ' + formatSize(v.readBps) + '/s　'}
              {v.writeBps != null && 'W ' + formatSize(v.writeBps) + '/s　'}
              {v.totalBps != null && 'Σ ' + formatSize(v.totalBps) + '/s　'}
              {v.busyPercent != null && v.busyPercent.toFixed(1) + '%'}
            </>
          ) : (
            v.reason
          )}
        </p>
      ))}
      {review.load && (
        <small>
          {en
            ? 'Short sample for the whole device or volume. Do not add values for shared devices.'
            : '短时采样覆盖整个卷或设备。同一设备的多个目录不能相加。'}
        </small>
      )}
      <details>
        <summary>{en ? 'File types' : '文件类别'}</summary>
        {inv.categories.map((c) => (
          <p key={c.name}>
            {c.name} · {c.files} · {formatSize(c.bytes)}
          </p>
        ))}
      </details>
      {inv.recommendations.map((t) => (
        <p key={t}>{t}</p>
      ))}
      {!review.approval && (
        <>
          <h3>
            {en ? 'Independent copy' : '独立副本建议容量'} · {formatSize(review.targetBytes)}
          </h3>
          <p>{review.basis}</p>
          {review.quotes.map((q, i) => (
            <p key={i}>
              <b>{q.product}</b>　{formatSize(q.bytes)} · {q.currency}{' '}
              {(q.priceCents / 100).toFixed(2)} · {q.observed}
              <small>{q.url}</small>
            </p>
          ))}
          {review.ignored > 0 && (
            <small>
              {en ? 'Excluded for capacity or date' : '因容量或报价日期不合适而排除'} ·{' '}
              {review.ignored}
            </small>
          )}
        </>
      )}
    </>
  )
}

export function WishDesk({ app, drives, en, busy, close, surface }: Props) {
  const prompt = useRef<HTMLTextAreaElement>(null)
  const [text, setText] = useState('')
  const [useModel, setUseModel] = useState(false)
  const [model, setModel] = useState('')
  const [plan, setPlan] = useState<WishPlan | null>(null)
  const [working, setWorking] = useState('')
  const [error, setError] = useState('')
  const [source, setSource] = useState('')
  const [path, setPath] = useState('')
  const [content, setContent] = useState<WishContent | null>(null)
  const [terms, setTerms] = useState('')
  const [redundant, setRedundant] = useState(false)
  const [ocr, setOCR] = useState(false)
  const search = contentTerms(terms)
  const [review, setReview] = useState<WishReview | null>(null)
  const [ids, setIDs] = useState<string[]>([])
  const [dirs, setDirs] = useState<string[]>([])
  const [parents, setParents] = useState<string[]>([])
  const [offers, setOffers] = useState('')
  const [storage, setStorage] = useState<WishStorage | null>(null)
  const [rows, setRows] = useState<ColdFile[]>([])
  const [page, setPage] = useState(0)
  const [pass, setPass] = useState('')
  const [repeat, setRepeat] = useState('')
  const [approved, setApproved] = useState(false)
  const [result, setResult] = useState<string[]>([])
  const [spent, setSpent] = useState(false)
  const running = useRef(false)
  const tr = (zh: string, english: string) => (en ? english : zh)
  const archive = plan?.kind === 'archive'
  const examples = [
    [
      tr('找回年报', 'Find reports'),
      tr(
        '我的 D 盘误删了几份去年创建的年报，帮我找回来',
        'Recover deleted annual reports created last year',
      ),
    ],
    [
      tr('评估扩容', 'Plan storage'),
      tr('检查硬盘负载、存储空间和冷热数据，给我扩容建议', 'Check storage capacity and workload'),
    ],
    [
      tr('加密归档', 'Encrypt files'),
      tr(
        '将 180 天未修改的冷数据加密打包，分成三份存入三个云同步目录',
        'Encrypt and archive cold data older than 180 days',
      ),
    ],
    [tr('还原分片', 'Restore archive'), tr('校验或还原加密归档分片', 'Verify or restore archive')],
    [
      tr('专业报告', 'Import evidence'),
      tr(
        '导入 HD Tune 和 Victoria 截图，保留原件并生成报告',
        'Import screenshots from HD Tune and Victoria',
      ),
    ],
  ]
  function invalidate() {
    if (plan?.kind === 'restore') setPath('')
    setReview(null)
    setContent(null)
    setTerms('')
    setOCR(false)
    setIDs([])
    setStorage(null)
    setApproved(false)
    setRows([])
    setPage(0)
    setPass('')
    setRepeat('')
    setResult([])
    setSpent(false)
    setError('')
  }
  function reset() {
    invalidate()
    setPlan(null)
    setRedundant(false)
    setDirs([])
    setParents([])
    setOffers('')
    setPath('')
    setSource('')
  }
  async function run(label: string, work: () => Promise<void>) {
    if (running.current) return
    running.current = true
    setError('')
    setWorking(label)
    try {
      await work()
    } catch (e) {
      setError(String(e))
    } finally {
      setWorking('')
      running.current = false
    }
  }
  const choose = tr('选择位置', 'Choose a location')
  const preview = tr('生成计划', 'Preview')
  const execute = tr('正在处理', 'Working')
  const pickDir = async (save: (v: string) => void) => {
    const dir = await app.SelectDirectory(choose)
    if (dir) {
      setApproved(false)
      save(dir)
    }
  }
  const sourceMenu = (
    <div className="wish-line">
      <Select
        size="small"
        disabled={!!working}
        placeholder={tr('选择实际来源，盘符只作提示', 'Choose a confirmed source')}
        aria-label={tr('选择来源', 'Select source')}
        value={source}
        onChange={(value) => {
          setSource(value)
          setContent(null)
          setApproved(false)
        }}
      >
        {source && !drives.some((d) => d.path === source) && (
          <SelectItem value={source}>{source}</SelectItem>
        )}
        {drives
          .filter((d) => d.path && d.driveType !== 'dev-placeholder')
          .map((d) => (
            <SelectItem value={d.path} key={d.path}>
              {formatDriveLabel(d, en ? 'en' : 'zh')}
            </SelectItem>
          ))}
      </Select>
      <Button
        size="small"
        onClick={() =>
          run(choose, async () => {
            const file = await app.SelectImageFile()
            if (file) {
              setSource(file)
              setContent(null)
              setApproved(false)
            }
          })
        }
      >
        <FolderOpen size={14} />
        {tr('选择镜像', 'Image')}
      </Button>
    </div>
  )
  const directoryList = (items: string[], set: (s: string[]) => void, max: number) => (
    <div>
      {items.map((d, i) => (
        <div className="wish-line" key={d}>
          <span>
            {i + 1}. {d}
          </span>
          <Button
            size="small"
            aria-label={tr('移除', 'Remove') + ' ' + d}
            onClick={() => {
              invalidate()
              set(items.filter((x) => x !== d))
            }}
          >
            <X size={13} />
          </Button>
        </div>
      ))}
      {items.length < max && (
        <Button
          size="small"
          onClick={() =>
            run(choose, () =>
              pickDir((v) => {
                if (items.includes(v)) throw new Error(tr('目录重复', 'Duplicate folder'))
                invalidate()
                set([...items, v])
              }),
            )
          }
        >
          <Plus size={13} />
          {tr('添加目录', 'Add folder')}
        </Button>
      )}
    </div>
  )
  const toggle = (id: string) => {
    setApproved(false)
    setContent(null)
    setIDs((prev) => (prev.includes(id) ? prev.filter((i) => i !== id) : [...prev, id]))
  }
  async function showPage(v: WishStorage, n: number) {
    const files = await app.WishFiles(v.inventory.digest, n)
    setPage(n)
    setRows(files)
  }
  const performFind = (existing: boolean) =>
    run(execute, async () => {
      if (!plan) return
      const file = existing
        ? await app.SelectFile(tr('选择扫描报告', 'Scan report'), 'JSON', '*.json')
        : ''
      if (existing && !file) return
      invalidate()
      const r = await app.FindWish(plan.digest, existing ? '' : source, existing ? '' : path, file)
      setReview(r)
      if (existing) setSource('')
    })
  return (
    <ModalRoot
      open
      onOpenChange={(open) => {
        if (!open && !running.current) close()
      }}
    >
      <ModalContent
        size="large"
        className="wish-desk"
        overlayClassName="wish-overlay"
        closeLabel={tr('关闭', 'Close')}
        hideCloseButton={!!working}
        onPointerDownOutside={(e) => e.preventDefault()}
        onOpenAutoFocus={(e) => {
          if (prompt.current) {
            e.preventDefault()
            prompt.current.focus()
          }
        }}
      >
        <ModalHeader className="wish-header">
          <Sparkles size={18} aria-hidden />
          {tr('存储助手', 'Storage assistant')}
          <small>
            {model.trim() ? tr('本机模型', 'Local model') : tr('离线规则', 'Offline rules')}
          </small>
        </ModalHeader>
        <ModalBody className="wish-body">
          <fieldset disabled={!!working}>
            {!plan ? (
              <>
                <h3>{tr('你想处理什么？', 'What would you like to do?')}</h3>
                <Textarea
                  ref={prompt}
                  rows={4}
                  aria-label={tr('输入需求', 'Request')}
                  maxLength={1200}
                  value={text}
                  onChange={(e) => setText(e.target.value)}
                  placeholder={examples[0][1]}
                />
                <div className="wish-line">
                  {examples.map(([label, v]) => (
                    <Button size="small" key={label} onClick={() => setText(v)}>
                      {label}
                    </Button>
                  ))}
                </div>
                <div>
                  <Checkbox
                    checked={useModel}
                    onChange={(enabled) => {
                      setUseModel(enabled)
                      if (!enabled) setModel('')
                    }}
                  >
                    {tr('使用本机 Ollama', 'Use local Ollama')}
                  </Checkbox>
                  {useModel && (
                    <div className="wish-model">
                      <p>
                        {tr(
                          '只向 127.0.0.1:11434 发送上方文字。请使用可信的本地模型，不要在需求中填写密码或私密内容。',
                          'Only the request is sent to 127.0.0.1:11434. Use a trusted local model. Never enter secrets in the request.',
                        )}
                      </p>
                      <Input
                        type="text"
                        aria-label={tr('模型名称', 'Model name')}
                        value={model}
                        placeholder={tr('填写已安装的模型名称', 'Installed model name')}
                        onChange={(e) => setModel(e.target.value)}
                      />
                    </div>
                  )}
                </div>
                <div className="wish-line">
                  <small>
                    <ShieldCheck size={13} />{' '}
                    {tr('预览不会扫描或写入文件', 'Preview never scans or writes files')}
                  </small>
                  <Button
                    variant="solid"
                    disabled={!text.trim() || (useModel && !model.trim())}
                    onClick={() =>
                      run(preview, async () => setPlan(await app.PlanWish(text, model.trim())))
                    }
                  >
                    {preview}
                    <ArrowRight size={14} />
                  </Button>
                </div>
              </>
            ) : (
              <>
                <div className="wish-line">
                  <b>{text}</b>
                  <Button size="small" onClick={reset}>
                    {tr('修改需求', 'Edit request')}
                  </Button>
                </div>
                <div className="wish-plan">
                  <small>
                    {plan.planner} · {plan.kind}
                  </small>
                  {plan.kind === 'recover' && (
                    <b>
                      {[
                        plan.driveHint,
                        plan.createdYear,
                        plan.keywords?.join(' / '),
                        plan.extensions?.join(', '),
                      ]
                        .filter(Boolean)
                        .join(' · ')}
                    </b>
                  )}
                  <ol>
                    {plan.steps.map((s) => (
                      <li key={s}>{s}</li>
                    ))}
                  </ol>
                  {plan.notices.map((n) => (
                    <p key={n}>{n}</p>
                  ))}
                </div>
                {(plan.kind === 'surface' || plan.kind === 'evidence') && (
                  <Button variant="solid" onClick={surface}>
                    {tr('打开扫盘与定级', 'Open surface scan & grading')}
                    <ArrowRight size={14} />
                  </Button>
                )}
                {busy && (
                  <p role="alert">
                    {tr('其他读测或恢复正在运行，请先等待。', 'Wait for other tasks to finish.')}
                  </p>
                )}
                {plan.kind === 'recover' && !spent && (
                  <>
                    <h3>{tr('核对来源', 'Confirm source')}</h3>
                    {sourceMenu}
                    <div className="wish-line">
                      <Button size="small" onClick={() => run(choose, () => pickDir(setPath))}>
                        {tr('选择独立输出位置', 'Select separate output location')}
                      </Button>
                      <span>{path}</span>
                    </div>
                    {!review ? (
                      <div className="wish-line">
                        <Button
                          variant="solid"
                          disabled={busy || !source || !path}
                          onClick={() => performFind(false)}
                        >
                          <FileSearch size={15} />
                          {tr('只读扫描并筛选', 'Scan and filter')}
                        </Button>
                        <Button size="small" disabled={busy} onClick={() => performFind(true)}>
                          {tr('筛选已有扫描报告', 'Filter existing scan report')}
                        </Button>
                      </div>
                    ) : (
                      <>
                        <p>
                          {tr('扫描报告', 'Report')} · {review.reportPath}
                        </p>
                        <p>
                          {tr('原来源', 'Original source')} · {review.source}
                        </p>
                        <b>
                          {tr('匹配', 'Matches')} {review.matchCount} · {tr('备选', 'Alternatives')}{' '}
                          {review.alternativeCount} · {tr('仅线索', 'Hints')} {review.hintCount}
                        </b>
                        {review.warnings?.map((w) => (
                          <small key={w}>{w}</small>
                        ))}
                        <CandidateList
                          label={tr('符合条件', 'Matched')}
                          total={review.matchCount}
                          rows={review.matches}
                          ids={ids}
                          toggle={toggle}
                        />
                        <CandidateList
                          label={tr('信息缺失 · 手动复核', 'Missing metadata · review')}
                          total={review.alternativeCount}
                          rows={review.alternatives}
                          ids={ids}
                          toggle={toggle}
                        />
                        <CandidateList
                          label={tr('仅有日志线索', 'Journal hints only')}
                          total={review.hintCount}
                          rows={review.hints}
                          ids={ids}
                        />
                        <details>
                          <summary>
                            {tr(
                              '可选 · 只读核对所选文件正文',
                              'Optional · Check selected file contents',
                            )}
                          </summary>
                          <p>
                            {tr(
                              '勾选 1–32 个候选，输入 1–8 个关键词。仅在本机读取可检索内容，单文件上限 8 MiB。',
                              'Select 1–32 files. Check up to 8 terms locally, up to 8 MiB each file.',
                            )}
                          </p>
                          <Checkbox
                            checked={ocr}
                            onChange={(value) => {
                              setOCR(value)
                              setContent(null)
                              setApproved(false)
                            }}
                          >
                            {tr(
                              '尝试本机 OCR 识别图片或扫描件',
                              'Try local OCR on images and scans',
                            )}
                          </Checkbox>
                          <div className="wish-line">
                            <Input
                              placeholder={tr('正文关键词，用逗号分隔', 'Terms, comma separated')}
                              value={terms}
                              onChange={(e) => {
                                setContent(null)
                                setTerms(e.target.value)
                                setApproved(false)
                              }}
                            />
                            <Button
                              size="small"
                              disabled={
                                busy ||
                                !source ||
                                !acceptedIDs(review, ids) ||
                                ids.length > 32 ||
                                !search.length ||
                                search.length > 8
                              }
                              onClick={() =>
                                run(execute, async () => {
                                  setApproved(false)
                                  setContent(null)
                                  setContent(
                                    await app.CheckWishContent(
                                      plan.digest,
                                      review.digest,
                                      source,
                                      ids,
                                      search,
                                      ocr,
                                    ),
                                  )
                                })
                              }
                            >
                              {tr('检索所选正文', 'Check contents')}
                            </Button>
                          </div>
                          {content && (
                            <div className="wish-list">
                              {content.results.map((r) => (
                                <p key={r.id}>
                                  <b>{r.id}</b> ·{' '}
                                  {r.status === 'matched'
                                    ? tr('命中', 'Matched')
                                    : r.status === 'not_found'
                                      ? tr('未命中', 'Not found')
                                      : r.status === 'unsupported'
                                        ? tr('不支持', 'Unsupported')
                                        : tr('无法判定', 'Unknown')}
                                  <small>
                                    {r.method} {r.matchedTerms?.join(' · ')} {r.reason}
                                  </small>
                                </p>
                              ))}
                            </div>
                          )}
                          <small>
                            {tr(
                              '检索结果仅供核对，不会改变勾选项。',
                              'Checking does not change your selection.',
                            )}
                          </small>
                        </details>
                        <Checkbox checked={approved} onChange={(value) => setApproved(value)}>
                          {tr(
                            '已核对来源、所选文件及输出位置',
                            'I reviewed the source, selection and destination',
                          )}
                        </Checkbox>
                        <Button
                          variant="solid"
                          disabled={
                            busy || !approved || !acceptedIDs(review, ids) || !source || !path
                          }
                          onClick={() =>
                            run(execute, async () => {
                              setSpent(true)
                              const r = await app.RecoverWish(
                                plan.digest,
                                review.digest,
                                source,
                                ids,
                                path,
                              )
                              setResult([
                                tr('已恢复', 'Recovered') +
                                  ' ' +
                                  (r.summary?.success ?? 0) +
                                  ' / ' +
                                  ids.length,
                                r.output,
                                r.manifest,
                                r.selection,
                              ])
                            })
                          }
                        >
                          {tr('恢复所选', 'Recover selected')} · {ids.length}
                        </Button>
                      </>
                    )}
                  </>
                )}
                {plan.kind === 'restore' && !spent && (
                  <>
                    <h3>
                      {tr('选择包含 archive.dr3 的目录', 'Choose folders containing archive.dr3')}
                    </h3>
                    {directoryList(parents, setParents, 3)}
                    <p>
                      {tr(
                        '先校验分片，再选择目标目录、核对哈希。还原前需再次输入归档密码。',
                        'Verify the parts first, choose an output, review the checksums and re-enter the password.',
                      )}
                    </p>
                    <div className="wish-line">
                      <Input
                        type="password"
                        showPasswordLabel={tr('显示密码', 'Show password')}
                        hidePasswordLabel={tr('隐藏密码', 'Hide password')}
                        autoComplete="off"
                        placeholder={tr('归档密码', 'Archive password')}
                        value={pass}
                        onChange={(e) => {
                          setPass(e.target.value)
                          setApproved(false)
                        }}
                      />
                      <Button
                        size="small"
                        disabled={busy || parents.length < 2 || !validPassword(pass, pass)}
                        onClick={() =>
                          run(execute, async () => {
                            setResult([])
                            setPath('')
                            setPass('')
                            setApproved(false)
                            const r = await app.VerifyWishArchive(plan.digest, parents, pass)
                            setResult([
                              tr('校验通过', 'Verified') +
                                ' · ' +
                                r.files +
                                ' · ' +
                                formatSize(r.bytes),
                              r.id,
                              ...r.parts.map((p) => p.path + ' · ' + p.sha256),
                            ])
                          })
                        }
                      >
                        {tr('只校验', 'Verify only')}
                      </Button>
                    </div>
                    <div className="wish-line">
                      <Button
                        size="small"
                        disabled={busy || !result.length}
                        onClick={() =>
                          run(choose, async () => {
                            const parent = await app.SelectDirectory(choose)
                            if (!parent) return
                            setApproved(false)
                            setPath('')
                            setPath(await app.PrepareWishRestore(plan.digest, parents, parent))
                          })
                        }
                      >
                        {tr('选择还原位置', 'Choose output')}
                      </Button>
                      <span>{path}</span>
                    </div>
                    <Checkbox
                      disabled={!path || !result.length}
                      checked={approved}
                      onChange={(value) => setApproved(value)}
                    >
                      {tr(
                        '已核对分片和目标位置，允许还原明文到新目录',
                        'I approve writing plaintext to a new subfolder at the selected destination',
                      )}
                    </Checkbox>
                    <Button
                      variant="solid"
                      disabled={
                        busy ||
                        !result.length ||
                        parents.length < 2 ||
                        !path ||
                        !approved ||
                        !validPassword(pass, pass)
                      }
                      onClick={() =>
                        run(execute, async () => {
                          setResult([])
                          setPath('')
                          setPass('')
                          setApproved(false)
                          const dest = await app.RestoreWishArchive(
                            plan.digest,
                            parents,
                            path,
                            pass,
                          )
                          setSpent(true)
                          setResult([tr('还原完成', 'Restored'), dest])
                        })
                      }
                    >
                      {tr('校验并还原', 'Verify and restore')}
                    </Button>
                  </>
                )}
                {(plan.kind === 'storage' || archive) && !spent && (
                  <>
                    <h3>{tr('分析范围', 'Analysis scope')}</h3>
                    {directoryList(dirs, setDirs, 64)}
                    {archive ? (
                      <>
                        <h3>
                          {tr('三个不同云服务的同步目录', 'Three different cloud sync folders')} ·{' '}
                          {parents.length} / 3
                        </h3>
                        <p>
                          {tr(
                            '请选择三个独立位置。预览会读取冷文件计算哈希，确认后才写入。程序无法核实云账户是否独立或是否已同步。',
                            'Use independent destinations. Preview hashes cold files. Cloud account independence and synchronization cannot be verified.',
                          )}
                        </p>
                        <Checkbox
                          checked={redundant}
                          onChange={(value) => {
                            invalidate()
                            setRedundant(value)
                          }}
                        >
                          {tr(
                            '启用冗余，任意两片和密码即可还原。每个目标约需原始大小的一半。',
                            'Redundancy. Restore with any two parts and password. Each destination needs about half the source size.',
                          )}
                        </Checkbox>
                        {directoryList(parents, setParents, 3)}
                      </>
                    ) : (
                      <div className="wish-line">
                        <Button
                          size="small"
                          onClick={() =>
                            run(choose, async () => {
                              const file = offers
                                ? ''
                                : await app.SelectFile('JSON', 'JSON', '*.json')
                              if (file || offers) {
                                invalidate()
                                setOffers(file)
                              }
                            })
                          }
                        >
                          {offers
                            ? tr('移除报价', 'Clear quotes')
                            : tr('可选 · 载入报价 JSON', 'Optional · Load quote JSON')}
                        </Button>
                        <span>{offers}</span>
                      </div>
                    )}
                    <Button
                      variant="solid"
                      disabled={busy || !dirs.length || (archive && parents.length !== 3)}
                      onClick={() =>
                        run(execute, async () => {
                          invalidate()
                          const v = await app.InspectWishParts(
                            plan.digest,
                            dirs,
                            parents,
                            offers,
                            redundant ? 2 : 3,
                          )
                          setStorage(v)
                          if (v.inventory.coldFiles) await showPage(v, 0)
                        })
                      }
                    >
                      {archive
                        ? tr('核对分片清单', 'Prepare inventory')
                        : tr('分析所选目录', 'Analyze folders')}
                    </Button>
                    {storage && (
                      <>
                        <Inventory review={storage} en={en} />
                        {storage.inventory.coldFiles > 0 && (
                          <>
                            <h3>
                              {tr('冷数据清单', 'Cold files')} · {page + 1} /{' '}
                              {Math.ceil(storage.inventory.coldFiles / 100)}
                            </h3>
                            <div className="wish-list">
                              {rows.map((row) => (
                                <p key={row.root + '/' + row.path}>
                                  {row.root + 1}. {row.path} · {formatSize(row.size)}
                                </p>
                              ))}
                            </div>
                            {storage.inventory.coldFiles > 100 && (
                              <div className="wish-line">
                                {[-1, 1].map((d) => (
                                  <Button
                                    size="small"
                                    key={d}
                                    disabled={
                                      page + d < 0 ||
                                      (page + d) * 100 >= storage.inventory.coldFiles
                                    }
                                    onClick={() => run(execute, () => showPage(storage, page + d))}
                                  >
                                    {d === 1 ? tr('下一页', 'Next') : tr('上一页', 'Previous')}
                                  </Button>
                                ))}
                              </div>
                            )}
                          </>
                        )}
                        {archive && storage.approval && (
                          <>
                            <h3>{tr('确认加密归档', 'Confirm encrypted archive')}</h3>
                            {storage.parts?.map((p, i) => (
                              <small key={p}>
                                {i + 1}. {p}
                              </small>
                            ))}
                            <p>
                              {storage.inventory.requiredParts === 2
                                ? tr(
                                    '还原需要任意两片和密码。密码至少 12 字节，另行保管。',
                                    'Keep the password separately (12 bytes minimum). Two parts and the password are needed.',
                                  )
                                : tr(
                                    '密码至少 12 字节，请另行保管。密码或任一分片丢失都将无法还原。',
                                    'Use at least 12 bytes. Keep the password separately. Losing it or any part prevents restoration.',
                                  )}
                            </p>
                            <div className="wish-line">
                              <Input
                                type="password"
                                showPasswordLabel={tr('显示密码', 'Show password')}
                                hidePasswordLabel={tr('隐藏密码', 'Hide password')}
                                autoComplete="new-password"
                                placeholder={tr('归档密码', 'Password')}
                                value={pass}
                                onChange={(e) => setPass(e.target.value)}
                              />
                              <Input
                                type="password"
                                showPasswordLabel={tr('显示密码', 'Show password')}
                                hidePasswordLabel={tr('隐藏密码', 'Hide password')}
                                autoComplete="new-password"
                                placeholder={tr('再次输入', 'Repeat password')}
                                value={repeat}
                                onChange={(e) => setRepeat(e.target.value)}
                              />
                            </div>
                            <Checkbox checked={approved} onChange={(value) => setApproved(value)}>
                              {tr(
                                '已核对全部冷文件和目的地，允许写入并由同步客户端上传',
                                'I approve these files and destinations, including upload by sync clients',
                              )}
                            </Checkbox>
                            <Button
                              variant="solid"
                              disabled={
                                busy ||
                                !approved ||
                                !validPassword(pass, repeat) ||
                                rows.length === 0
                              }
                              onClick={() =>
                                run(execute, async () => {
                                  if (!storage.approval) return
                                  setPass('')
                                  setRepeat('')
                                  setSpent(true)
                                  const r = await app.ArchiveWish(
                                    plan.digest,
                                    storage.approval,
                                    pass,
                                  )
                                  setResult([
                                    tr(
                                      '三片本地校验完成，请另行核实云端同步',
                                      'Local verification complete. Check cloud sync separately.',
                                    ),
                                    ...r.parts.map((p) => p.path + ' · ' + p.sha256),
                                  ])
                                })
                              }
                            >
                              {tr('加密并写入三个目录', 'Encrypt and write three parts')}
                            </Button>
                          </>
                        )}
                      </>
                    )}
                  </>
                )}
                {result.length > 0 && (
                  <div className="wish-plan" role="status">
                    <Check size={16} />
                    {result.map((s) => (
                      <p key={s}>{s}</p>
                    ))}
                  </div>
                )}
                {spent && (
                  <Button size="small" onClick={reset}>
                    {tr('返回需求', 'Back to request')}
                  </Button>
                )}
              </>
            )}
          </fieldset>
          {error && <ErrorAlert>{error}</ErrorAlert>}
        </ModalBody>
        {working && (
          <ModalFooter role="status">
            <span>{working}…</span>
            {working === execute && (
              <Button
                size="small"
                onClick={() => void app.StopWish().catch((e) => setError(String(e)))}
              >
                {tr('停止', 'Stop')}
              </Button>
            )}
          </ModalFooter>
        )}
      </ModalContent>
    </ModalRoot>
  )
}
