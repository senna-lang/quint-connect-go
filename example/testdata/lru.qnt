module lru {
  var order: List[int]
  var phase: int

  action init = all {
    order' = List(),
    phase' = 0,
  }

  def dropKey(xs: List[int], k: int): List[int] =
    xs.select(x => x != k)

  def touch(xs: List[int], k: int): List[int] = {
    val updated = dropKey(xs, k).append(k)
    if (updated.length() > 2) updated.slice(1, updated.length()) else updated
  }

  action insert = {
    nondet key = (
      if (phase == 0) Set(1)
      else if (phase == 1) Set(2)
      else if (phase == 3) Set(3)
      else if (phase == 4) Set(1)
      else Set(0)
    ).oneOf()
    all {
      phase == 0 or phase == 1 or phase == 3 or phase == 4,
      order' = touch(order, key),
      phase' = phase + 1,
    }
  }

  action lookup = {
    nondet key = Set(1).oneOf()
    all {
      phase == 2,
      order.select(x => x == key).length() > 0,
      order' = touch(order, key),
      phase' = phase + 1,
    }
  }

  action step = any {
    insert,
    lookup,
  }
}
