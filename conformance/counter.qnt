// Counter for the shared conformance corpus.
//
// init stores 0. add increases count by a nondeterministic pick in 1..3.
// act records the action and that pick. quint test does not emit mbt::
// metadata; quint run --mbt does. act is ordinary state, so both traces
// name the action the implementation must perform and the pick it must reuse.
module counter {
  type Act =
    | Init
    | Add({ n: int })

  var count: int
  var act: Act

  action init = all {
    count' = 0,
    act' = Init,
  }

  action add = {
    nondet n = 1.to(3).oneOf()
    all {
      count' = count + n,
      act' = Add({ n: n }),
    }
  }

  action step = add

  run namedTest = init.then(2.reps(_ => add)).expect(and {
    count >= 2,
    count <= 6,
  })
}
