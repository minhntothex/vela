// Type check only: every generated function has a fixture with the same
// parameters and a compatible result. A failure names the function.
import type * as GeneratedExecutions from '../src/bindings/github.com/minhntothex/vela/internal/app/executions'
import type * as GeneratedLocal from '../src/bindings/github.com/minhntothex/vela/internal/app/local'
import type * as GeneratedManagement from '../src/bindings/github.com/minhntothex/vela/internal/app/management'
import type * as GeneratedRuns from '../src/bindings/github.com/minhntothex/vela/internal/app/runs'
import type * as GeneratedService from '../src/bindings/github.com/minhntothex/vela/internal/desktop/service'
import type * as executions from './fixtures/executions'
import type * as local from './fixtures/local'
import type * as management from './fixtures/management'
import type * as runs from './fixtures/runs'
import type * as service from './fixtures/service'

type Same<A, B> = [A] extends [B] ? [B] extends [A] ? true : false : false

type Mismatch<Generated, Fixture> = {
  [K in keyof Generated]:
    K extends keyof Fixture
      ? Generated[K] extends (...args: infer A) => PromiseLike<infer R>
        ? Fixture[K] extends (...args: infer FixtureA) => Promise<infer FixtureR>
          ? Same<FixtureA, A> extends true ? [FixtureR] extends [R] ? never : K : K
          : K
        : K
      : K
}[keyof Generated]

type None<T extends never> = T

export type Checked = [
  None<Mismatch<typeof GeneratedExecutions, typeof executions>>,
  None<Mismatch<typeof GeneratedLocal, typeof local>>,
  None<Mismatch<typeof GeneratedManagement, typeof management>>,
  None<Mismatch<typeof GeneratedRuns, typeof runs>>,
  None<Mismatch<typeof GeneratedService, typeof service>>,
]
