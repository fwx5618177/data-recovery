import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { Button, Checkbox, CloseButton, ErrorAlert, Input } from './index'
import { SurfaceLocation } from '../pages/SurfaceLocation'

describe('桌面共享控件', () => {
  it('普通操作和关闭按钮不会提交表单，提交按钮保留原生禁用状态', () => {
    const html = renderToStaticMarkup(
      <form>
        <Button>定位报告</Button>
        <CloseButton />
        <Button variant="solid" type="submit" disabled>
          扫描
        </Button>
      </form>,
    )
    expect(html).toContain('data-minerva="button"')
    expect(html).toContain('data-minerva="icon-button"')
    expect(html.match(/type="button"/g)).toHaveLength(2)
    expect(html).toContain('aria-label="关闭"')
    expect(html).toMatch(/<button(?=[^>]*type="submit")(?=[^>]*disabled="")[^>]*>/)
  })

  it('保持文件部分选中、输入约束与错误提示的可访问语义', () => {
    const html = renderToStaticMarkup(
      <>
        <Checkbox aria-label="当前页" indeterminate />
        <Input aria-label="序列号" maxLength={64} disabled />
        <ErrorAlert>未找到磁盘</ErrorAlert>
      </>,
    )
    expect(html).toContain('aria-checked="mixed"')
    expect(html).toContain('aria-label="当前页"')
    expect(html).toMatch(
      /<input(?=[^>]*aria-label="序列号")(?=[^>]*maxLength="64")(?=[^>]*disabled="")[^>]*>/i,
    )
    expect(html).toContain('role="alert"')
    expect(html).toContain('未找到磁盘')
  })

  it('扫盘、导入和截图共用目的地，无法取得的默认目录不可选', () => {
    const html = renderToStaticMarkup(
      <SurfaceLocation
        en={false}
        locations={{ desktop: '/desktop', documents: '/docs' }}
        output="/docs"
        pdf
        setPDF={() => {}}
        setOutput={() => {}}
        chooseOutput={() => {}}
      />,
    )
    expect(html).toMatch(/<button[^>]+aria-pressed="true"[^>]*><span[^>]*>个人文档/)
    expect(html).toMatch(/<button[^>]+disabled=""[^>]*><span[^>]*>安装目录/)
    expect(html).toMatch(/<input(?=[^>]*type="checkbox")(?=[^>]*checked="")[^>]*>/)
  })
})
