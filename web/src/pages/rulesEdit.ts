import type { RuleInput } from '../api/endpoints'

export type EditableRule = RuleInput & {
  id?: number
  source?: string
  group_name?: string
}

/**
 * 生成编辑弹窗的草稿。
 *
 * 保留 id 供更新接口拼 URL；不回传 source，避免只改备注也触发来源写入。
 * remark 统一归一为空串，textarea 不出现 undefined。
 */
export function ruleEditDraft(row: EditableRule): EditableRule {
  return {
    id: row.id,
    rule_type: row.rule_type,
    rule_param: row.rule_param,
    rule_config: row.rule_config,
    resolve_dns: row.resolve_dns,
    enabled: row.enabled,
    remark: row.remark ?? '',
  }
}
