import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  applySystemUpdateMutation,
  checkSystemUpdateOptions,
  restartSystemMutation,
} from '@/client/@tanstack/react-query.gen'
import { checkSystemUpdate } from '@/client/sdk.gen'
import {
  Check,
  Copy,
  Download,
  ExternalLink,
  RefreshCw,
  RotateCw,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'
import { useFormatDateTime } from '@/lib/format'
import { useCan } from '@/lib/session'
import { formatAppVersion } from '@/lib/version'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Separator } from '@/components/ui/separator'
import { ReleaseNotesMarkdown } from './release-notes-markdown'

function CopyableCommand({ command }: { command: string }) {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(command)
      setCopied(true)
      setTimeout(() => setCopied(false), 1800)
    } catch {
      toast.error(t('Could not copy to clipboard.'))
    }
  }

  return (
    <div className='relative rounded-md border bg-muted/50 p-3 pr-10 font-mono text-xs break-all whitespace-pre-wrap'>
      {command}
      <Button
        type='button'
        variant='ghost'
        size='icon'
        className='absolute top-1.5 right-1.5 size-7'
        onClick={() => void handleCopy()}
        aria-label={t('Copy command')}
      >
        {copied ? (
          <Check className='size-3.5 text-emerald-600' />
        ) : (
          <Copy className='size-3.5' />
        )}
      </Button>
    </div>
  )
}

async function waitForHealthAndReload() {
  const deadline = Date.now() + 240_000
  await new Promise((r) => setTimeout(r, 3000))
  while (Date.now() < deadline) {
    try {
      const res = await fetch('/api/health', { cache: 'no-store' })
      if (res.ok) {
        window.location.reload()
        return
      }
    } catch {
      // Server is restarting; keep polling.
    }
    await new Promise((r) => setTimeout(r, 2500))
  }
}

export function SystemUpdateBadge({ version }: { version: string }) {
  const { t } = useTranslation()
  const can = useCan()
  const canRead = can('setting:read')
  const canUpdate = can('system:update')
  const formatDateTime = useFormatDateTime()
  const queryClient = useQueryClient()

  const [open, setOpen] = useState(false)
  const [rechecking, setRechecking] = useState(false)
  const [restarting, setRestarting] = useState(false)

  const baseQueryOptions = checkSystemUpdateOptions({
    query: { force: false },
  })
  const { data, isLoading } = useQuery({
    ...baseQueryOptions,
    enabled: canRead,
    staleTime: 20 * 60 * 1000,
    retry: false,
  })

  const applyMutation = useMutation({
    ...applySystemUpdateMutation({ timeout: 10 * 60 * 1000 }),
    onSuccess: (res) => {
      toast.success(
        t('Updated binary to {{version}}. Restart to activate it.', {
          version: formatAppVersion(res.installedVersion ?? ''),
        })
      )
      void queryClient.invalidateQueries({
        queryKey: baseQueryOptions.queryKey,
      })
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })

  const restartMutation = useMutation({
    ...restartSystemMutation(),
    onSuccess: () => {
      setRestarting(true)
      toast.info(
        t(
          'Graceful restart scheduled. Waiting for active tasks to drain before reconnecting…'
        )
      )
      void waitForHealthAndReload()
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })

  const handleForceCheck = async () => {
    setRechecking(true)
    try {
      const { data: fresh } = await checkSystemUpdate({
        query: { force: true },
        throwOnError: true,
      })
      queryClient.setQueryData(baseQueryOptions.queryKey, fresh)
      if (fresh.warning) {
        toast.warning(fresh.warning)
      } else if (fresh.hasUpdate) {
        toast.info(
          t('New version {{version}} is available.', {
            version: formatAppVersion(fresh.latestVersion ?? ''),
          })
        )
      } else {
        toast.success(t('You are running the latest version.'))
      }
    } catch (err) {
      toast.error(apiErrorMessage(err))
    } finally {
      setRechecking(false)
    }
  }

  const displayVersion = formatAppVersion(data?.currentVersion || version)
  if (!displayVersion) return null

  if (!canRead) {
    return (
      <Badge
        variant='secondary'
        className='h-5 rounded-full px-1.5 py-0 font-normal group-data-[collapsible=icon]:hidden'
      >
        {displayVersion}
      </Badge>
    )
  }

  const hasUpdate = Boolean(data?.hasUpdate)
  const latestLabel = formatAppVersion(data?.latestVersion ?? '')
  const channel = data?.buildChannel || 'source'
  const canSelfUpdate = Boolean(data?.canSelfUpdate) && canUpdate
  const restartRequired =
    Boolean(data?.restartRequired) ||
    Boolean(applyMutation.data?.restartRequired)

  const targetImage = data?.dockerImage
    ? `${data.dockerImage}:${latestLabel || 'latest'}`
    : ''

  const dockerUpgradeCmd = ['docker compose pull', 'docker compose up -d'].join(
    '\n'
  )

  const kubernetesUpgradeCmd = targetImage
    ? `kubectl set image deploy/suno2api suno2api=${targetImage}`
    : ''

  const channelLabel =
    channel === 'kubernetes'
      ? t('Kubernetes')
      : channel === 'container'
        ? t('Docker container')
        : channel === 'binary'
          ? t('Standalone binary')
          : t('Source build')

  return (
    <>
      <button
        type='button'
        onClick={() => setOpen(true)}
        aria-label={
          hasUpdate
            ? t('Version {{version}} (update available)', {
                version: displayVersion,
              })
            : t('Version {{version}}', { version: displayVersion })
        }
        className='relative inline-flex items-center rounded-full group-data-[collapsible=icon]:hidden focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none'
      >
        <Badge
          variant={hasUpdate ? 'default' : 'secondary'}
          className={
            hasUpdate
              ? 'h-5 cursor-pointer gap-1 rounded-full bg-amber-500/15 px-1.5 py-0 font-normal text-amber-700 hover:bg-amber-500/25 dark:text-amber-300'
              : 'h-5 cursor-pointer rounded-full px-1.5 py-0 font-normal hover:bg-secondary/80'
          }
        >
          <span>{displayVersion}</span>
          {hasUpdate && (
            <span
              aria-hidden='true'
              className='size-1.5 animate-pulse rounded-full bg-amber-500'
            />
          )}
        </Badge>
      </button>

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className='sm:max-w-lg'>
          <DialogHeader>
            <DialogTitle>{t('System Version & Updates')}</DialogTitle>
            <DialogDescription>
              {hasUpdate && latestLabel
                ? t('A new release {{version}} is available.', {
                    version: latestLabel,
                  })
                : t('Check whether a newer Suno2API release is available.')}
            </DialogDescription>
          </DialogHeader>

          <div className='space-y-4 text-sm'>
            <div className='grid grid-cols-2 gap-3 rounded-md border p-3'>
              <div>
                <div className='text-xs text-muted-foreground'>
                  {t('Current version')}
                </div>
                <div className='mt-0.5 font-mono font-medium'>
                  {displayVersion}
                </div>
              </div>
              <div>
                <div className='text-xs text-muted-foreground'>
                  {t('Latest release')}
                </div>
                <div className='mt-0.5 font-mono font-medium'>
                  {isLoading ? '…' : latestLabel || '—'}
                </div>
              </div>
              <div>
                <div className='text-xs text-muted-foreground'>
                  {t('Deployment channel')}
                </div>
                <div className='mt-0.5'>{channelLabel}</div>
              </div>
              <div>
                <div className='text-xs text-muted-foreground'>
                  {t('Last checked')}
                </div>
                <div className='mt-0.5 text-xs'>
                  {data?.checkedAt ? formatDateTime(data.checkedAt) : '—'}
                </div>
              </div>
            </div>

            {data?.warning && (
              <div className='rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-200'>
                {data.warning}
              </div>
            )}

            {data?.release?.body && (
              <div className='space-y-1.5'>
                <div className='flex items-center justify-between'>
                  <span className='text-xs font-medium text-muted-foreground'>
                    {t('Release notes')}
                  </span>
                  {data.release.htmlUrl && (
                    <a
                      href={data.release.htmlUrl}
                      target='_blank'
                      rel='noreferrer'
                      className='inline-flex items-center gap-1 text-xs text-primary hover:underline'
                    >
                      {t('View on GitHub')}
                      <ExternalLink className='size-3' />
                    </a>
                  )}
                </div>
                <ScrollArea className='h-44 rounded-md border bg-muted/30 p-3'>
                  <ReleaseNotesMarkdown content={data.release.body} />
                </ScrollArea>
              </div>
            )}

            <Separator />

            {channel === 'kubernetes' && (
              <div className='space-y-2'>
                <div className='text-xs font-medium text-muted-foreground'>
                  {t('Upgrade via Kubernetes')}
                </div>
                {kubernetesUpgradeCmd && (
                  <CopyableCommand command={kubernetesUpgradeCmd} />
                )}
                {targetImage && (
                  <p className='text-xs text-muted-foreground'>
                    {t('Image: {{image}}', {
                      image: targetImage,
                    })}
                  </p>
                )}
              </div>
            )}

            {channel === 'container' && (
              <div className='space-y-2'>
                <div className='text-xs font-medium text-muted-foreground'>
                  {t('Upgrade via Docker Compose')}
                </div>
                <CopyableCommand command={dockerUpgradeCmd} />
                {targetImage && (
                  <p className='text-xs text-muted-foreground'>
                    {t('Image: {{image}}', {
                      image: targetImage,
                    })}
                  </p>
                )}
              </div>
            )}

            {channel === 'binary' && !canSelfUpdate && (
              <div className='space-y-2 text-xs text-muted-foreground'>
                <p>
                  {t(
                    'Download the latest archive from GitHub Releases, or enable SUNO2API_UPDATE_SELF_UPDATE_ENABLED=true to allow verified in-place binary updates.'
                  )}
                </p>
              </div>
            )}

            {channel === 'source' && (
              <p className='text-xs text-muted-foreground'>
                {t(
                  'This instance was built from source. Pull the latest tag and rebuild to upgrade.'
                )}
              </p>
            )}

            {restartRequired && (
              <div className='rounded-md border border-emerald-500/40 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-800 dark:text-emerald-200'>
                {t(
                  'The updated binary is installed on disk. Restart the service to activate it.'
                )}
              </div>
            )}
          </div>

          <DialogFooter className='flex-wrap gap-2 sm:justify-between'>
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={rechecking || applyMutation.isPending || restarting}
              onClick={() => void handleForceCheck()}
            >
              <RefreshCw
                className={
                  rechecking
                    ? 'mr-1.5 size-3.5 animate-spin'
                    : 'mr-1.5 size-3.5'
                }
              />
              {t('Check again')}
            </Button>

            <div className='flex items-center gap-2'>
              {canSelfUpdate && hasUpdate && !restartRequired && (
                <Button
                  type='button'
                  size='sm'
                  disabled={applyMutation.isPending || restarting}
                  onClick={() => applyMutation.mutate({})}
                >
                  <Download className='mr-1.5 size-3.5' />
                  {applyMutation.isPending
                    ? t('Updating…')
                    : t('Update binary')}
                </Button>
              )}
              {canSelfUpdate && restartRequired && (
                <Button
                  type='button'
                  size='sm'
                  disabled={restartMutation.isPending || restarting}
                  onClick={() => restartMutation.mutate({})}
                >
                  <RotateCw
                    className={
                      restarting
                        ? 'mr-1.5 size-3.5 animate-spin'
                        : 'mr-1.5 size-3.5'
                    }
                  />
                  {restarting ? t('Restarting…') : t('Graceful restart')}
                </Button>
              )}
              <Button
                type='button'
                variant='secondary'
                size='sm'
                onClick={() => setOpen(false)}
              >
                {t('Close')}
              </Button>
            </div>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  )
}
