// Stands in for your own database or API.
export interface Order { id: string; status: 'packed' | 'shipped' | 'delivered'; carrier?: string }

const orders: Order[] = [
  { id: 'A-1001', status: 'shipped', carrier: 'DHL' },
  { id: 'A-1002', status: 'packed' },
];

export async function findOrder(id: string): Promise<Order | undefined> {
  return orders.find((order) => order.id === id);
}
