// Contract between M6.3 (mounts this for a selected run) and M6.4 (implements it).
export function LiveMonitor({ runId, onBack }: { runId: string; onBack: () => void }) {
  return <section aria-label={`Run ${runId}`}>
    <button type="button" className="link" onClick={onBack}>← Executions</button>
    <p>Live monitor is not connected yet.</p>
  </section>
}
