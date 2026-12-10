/** Match the backend's administrative roles without granting observers admin UI access. */
export function isAdminRole(role: string | null | undefined): boolean {
  return role === 'admin' || role === 'super_admin'
}
