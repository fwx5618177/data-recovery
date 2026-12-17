import type { ComponentProps, ReactNode } from 'react'
import {
  Alert,
  IconButton,
  Button as MinervaButton,
  Checkbox as MinervaCheckbox,
  Input as MinervaInput,
} from 'minerva-design'
import { X } from 'lucide-react'
import 'minerva-design/tokens.css'
import 'minerva-design/styles/icon-button.css'
import 'minerva-design/styles/segmented-control.css'
import 'minerva-design/styles/button.css'
import 'minerva-design/styles/checkbox.css'
import 'minerva-design/styles/input.css'
import 'minerva-design/styles/alert.css'
import 'minerva-design/styles/modal.css'
import 'minerva-design/styles/textarea.css'
import 'minerva-design/styles/select.css'
import './controls.css'

// 普通操作默认不提交表单。只给明确的提交入口设置 type="submit"。
export function Button({
  variant = 'outline',
  color = variant === 'solid' || variant === 'link' ? 'primary' : 'neutral',
  type = 'button',
  ...props
}: ComponentProps<typeof MinervaButton>) {
  return <MinervaButton type={type} variant={variant} color={color} {...props} />
}

export function Checkbox(props: ComponentProps<typeof MinervaCheckbox>) {
  return <MinervaCheckbox size="small" {...props} />
}

export function Input(props: ComponentProps<typeof MinervaInput>) {
  return <MinervaInput size="small" {...props} />
}

export function ErrorAlert({ children }: { children: ReactNode }) {
  return (
    <Alert color="danger" role="alert" size="small" animation={false}>
      {children}
    </Alert>
  )
}

export {
  Alert,
  SegmentedControl,
  ModalRoot,
  ModalContent,
  ModalHeader,
  ModalBody,
  ModalFooter,
  Textarea,
  Select,
  SelectItem,
} from 'minerva-design'

type CloseProps = Pick<
  ComponentProps<typeof IconButton>,
  'onClick' | 'disabled' | 'title' | 'aria-label'
>
export function CloseButton({ 'aria-label': label = '关闭', title = label, ...props }: CloseProps) {
  return (
    <IconButton
      type="button"
      label={label}
      title={title}
      size="small"
      showTooltip={false}
      {...props}
    >
      <X size={14} aria-hidden="true" />
    </IconButton>
  )
}
