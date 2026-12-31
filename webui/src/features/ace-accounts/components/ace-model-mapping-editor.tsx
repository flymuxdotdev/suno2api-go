import { Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { type AceModelMappingRow, nextAceMappingRowId } from '../utils'

export function AceModelMappingEditor({
  rows,
  onChange,
  idPrefix = 'ace',
}: {
  rows: AceModelMappingRow[]
  onChange: (rows: AceModelMappingRow[]) => void
  idPrefix?: string
}) {
  const { t } = useTranslation()

  const addRow = () => {
    onChange([
      ...rows,
      { id: nextAceMappingRowId(), from: '', to: 'acemusic-v1.1' },
    ])
  }

  const updateRow = (id: string, patch: Partial<AceModelMappingRow>) => {
    onChange(rows.map((r) => (r.id === id ? { ...r, ...patch } : r)))
  }

  const removeRow = (id: string) => {
    onChange(rows.filter((r) => r.id !== id))
  }

  return (
    <div className='space-y-2'>
      <div className='flex items-center justify-between'>
        <Label>{t('Model mapping')}</Label>
        <Button type='button' variant='outline' size='sm' onClick={addRow}>
          <Plus className='size-3.5' />
          {t('Add mapping')}
        </Button>
      </div>

      {rows.length === 0 ? (
        <p className='text-xs text-muted-foreground'>
          {t(
            'Optional. Rewrite requested client model IDs to specific upstream ACE models (e.g. default -> acemusic-v1.1).'
          )}
        </p>
      ) : (
        <div className='space-y-2'>
          {rows.map((row, idx) => (
            <div key={row.id} className='flex items-center gap-2'>
              <Input
                id={`${idPrefix}-mm-from-${idx}`}
                className='font-mono text-xs'
                placeholder={t('Client model ID')}
                value={row.from}
                onChange={(e) => updateRow(row.id, { from: e.target.value })}
                aria-label={t('Client model ID')}
              />
              <span className='shrink-0 text-xs text-muted-foreground'>→</span>
              <Input
                id={`${idPrefix}-mm-to-${idx}`}
                className='font-mono text-xs'
                placeholder={t('Upstream ACE model')}
                value={row.to}
                onChange={(e) => updateRow(row.id, { to: e.target.value })}
                aria-label={t('Upstream ACE model')}
              />
              <Button
                type='button'
                variant='ghost'
                size='icon'
                className='size-8 shrink-0 text-muted-foreground hover:text-destructive'
                onClick={() => removeRow(row.id)}
                aria-label={t('Remove mapping')}
              >
                <Trash2 className='size-3.5' />
              </Button>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
