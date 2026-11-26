import { Component, type ErrorInfo, type ReactNode } from 'react'
import { brandName } from '../lib/brand'
import { openReport, reportError } from '../lib/errors'

/**
 * Keeps one broken page from taking the whole app with it. The menus stay, the error is recorded,
 * and the person gets a way forward instead of a blank screen.
 */
export class ErrorBoundary extends Component<{ children: ReactNode; /** Changing this clears the error, such as on moving to another page. */ resetKey?: string; /** Outside the app's frame there are no menus and no report panel. */ bare?: boolean }, { failed: boolean; key?: string }> {
  state: { failed: boolean; key?: string } = { failed: false, key: undefined }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  // The error belongs to the page it happened on: moving to another page clears it.
  static getDerivedStateFromProps(props: { resetKey?: string }, state: { key?: string }) {
    return props.resetKey === state.key ? null : { key: props.resetKey, failed: false }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    reportError(error, info.componentStack ?? '')
  }

  render() {
    if (!this.state.failed) return this.props.children
    return (
      <div className={this.props.bare ? 'center-page' : undefined} role="alert">
        <div className="empty page-broke">
          <h2>This page hit a problem</h2>
          <p>It's a fault in {brandName()}, not something you did. It was recorded so it can be fixed. Reloading usually gets the page back.</p>
          <div className="form-actions">
            <button type="button" className="btn primary" onClick={() => window.location.reload()}>Reload</button>
            {!this.props.bare && <button type="button" className="btn" onClick={openReport}>Say what you were doing</button>}
          </div>
        </div>
      </div>
    )
  }
}
