import { NavLink, Route, Routes } from 'react-router-dom'
import { useDeploymentEvents } from './api/events'
import { useMe } from './api/queries'
import { DeploymentDetail } from './routes/DeploymentDetail'
import { Deployments } from './routes/Deployments'
import { NewDeployment } from './routes/NewDeployment'
import { NotFound } from './routes/NotFound'

export function App() {
  // One subscription for the whole app. Events invalidate queries rather than
  // carrying state, so no screen needs its own connection.
  useDeploymentEvents()
  const me = useMe()

  return (
    <div className="app">
      <header className="topbar">
        <div className="topbar-inner">
          <NavLink className="brand" to="/">
            taildeploy
          </NavLink>
          <NavLink to="/new">New deployment</NavLink>
          {me.data?.authenticated === true && (
            <span className="whoami" title={me.data.name}>
              {me.data.login}
            </span>
          )}
        </div>
      </header>
      <main className="container">
        <Routes>
          <Route path="/" element={<Deployments />} />
          <Route path="/new" element={<NewDeployment />} />
          <Route path="/d/:name" element={<DeploymentDetail />} />
          <Route path="*" element={<NotFound />} />
        </Routes>
      </main>
    </div>
  )
}
