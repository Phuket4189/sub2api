/**
 * Admin Scheduled Tests API endpoints
 * Handles scheduled test plan management for account connectivity monitoring
 */

import { apiClient } from '../client'
import type {
  ScheduledTestPlan,
  ScheduledTestResult,
  CreateScheduledTestPlanRequest,
  UpdateScheduledTestPlanRequest
} from '@/types'

export const CANDY_PLAN_PROMPT = `在一个黑色的袋子里放有三种口味的糖果，每种糖果有两种不同的形状（圆形和五角星形，不同的形状靠手感可以分辨）。现已知不同口味的糖和不同形状的数量统计如下表。参赛者需要在活动前决定摸出的糖果数目，那么，最少取出多少个糖果才能保证手中同时拥有不同形状的苹果味和桃子味的糖？（同时手中有圆形苹果味匹配五角星桃子味糖果，或者有圆形桃子味匹配五角星苹果味糖果都满足要求）
苹果味 桃子味 西瓜味
圆形 7 9 8
五角星形 7 6 4`

export interface PelicanPlanConfig {
  question_kind?: string
  prompt: string
  reasoning_effort: string
  parallel_count: number
  model_id?: string
  quality?: unknown
}
export type ScheduledPlan = ScheduledTestPlan & { pelican_config?: PelicanPlanConfig | null }
export type ScheduledResult = ScheduledTestResult & { pelican_config?: PelicanPlanConfig | null }

export function isCandyPlan(plan: ScheduledPlan) {
  return !!plan.pelican_config && !plan.pelican_config.quality &&
    (plan.pelican_config.question_kind === 'candy' || plan.pelican_config.prompt.trim() === CANDY_PLAN_PROMPT)
}

function normalizePlan(plan: ScheduledPlan): ScheduledPlan {
  return { ...plan, test_kind: isCandyPlan(plan) ? 'candy' : 'connection' }
}

/**
 * List all scheduled test plans for an account
 * @param accountId - Account ID
 * @returns List of scheduled test plans
 */
export async function listByAccount(accountId: number): Promise<ScheduledPlan[]> {
  const { data } = await apiClient.get<ScheduledPlan[]>(
    `/admin/accounts/${accountId}/scheduled-test-plans`
  )
  return (data ?? []).map(normalizePlan)
}

/**
 * Create a new scheduled test plan
 * @param req - Plan creation request
 * @returns Created plan
 */
export async function create(req: CreateScheduledTestPlanRequest): Promise<ScheduledPlan> {
  const { test_kind, ...fields } = req
  const body = test_kind === 'candy' ? {
    ...fields, auto_recover: false,
    pelican_config: { question_kind: 'candy', prompt: CANDY_PLAN_PROMPT, reasoning_effort: 'high', parallel_count: 1 }
  } : fields
  const { data } = await apiClient.post<ScheduledPlan>(
    '/admin/scheduled-test-plans',
    body
  )
  return normalizePlan(data)
}

/**
 * Update an existing scheduled test plan
 * @param id - Plan ID
 * @param req - Fields to update
 * @returns Updated plan
 */
export async function update(id: number, req: UpdateScheduledTestPlanRequest): Promise<ScheduledPlan> {
  const { data } = await apiClient.put<ScheduledPlan>(
    `/admin/scheduled-test-plans/${id}`,
    req
  )
  return normalizePlan(data)
}

/**
 * Delete a scheduled test plan
 * @param id - Plan ID
 */
export async function deletePlan(id: number): Promise<void> {
  await apiClient.delete(`/admin/scheduled-test-plans/${id}`)
}

/**
 * List test results for a plan
 * @param planId - Plan ID
 * @param limit - Optional max number of results to return
 * @returns List of test results
 */
export async function listResults(planId: number, limit?: number): Promise<ScheduledResult[]> {
  const { data } = await apiClient.get<ScheduledResult[]>(
    `/admin/scheduled-test-plans/${planId}/results`,
    {
      params: limit ? { limit } : undefined
    }
  )
  return data ?? []
}

export const scheduledTestsAPI = {
  listByAccount,
  create,
  update,
  delete: deletePlan,
  listResults
}

export default scheduledTestsAPI
