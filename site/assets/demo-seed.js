// Idempotent seed script for the mongo-go README SQL demo (database: demo_shop).
// Usage: mongo-go mongodb://localhost:27017/demo_shop --quiet -f site/assets/demo-seed.js

db.users.drop();
db.orders.drop();

db.users.insertMany([
  { _id: 1, name: "Alice Chen",  tier: "gold",   city: "Singapore", spent: 1480.50 },
  { _id: 2, name: "Bob Smith",   tier: "gold",   city: "Tokyo",     spent: 920.00  },
  { _id: 3, name: "Carol Lin",   tier: "silver", city: "Shanghai",  spent: 645.00  },
  { _id: 4, name: "David Park",  tier: "gold",   city: "Seoul",     spent: 1120.00 },
  { _id: 5, name: "Eva Muller",  tier: "silver", city: "Berlin",    spent: 410.00  },
  { _id: 6, name: "Frank Wu",    tier: "bronze", city: "Shenzhen",  spent: 185.00  },
  { _id: 7, name: "Grace Tan",   tier: "gold",   city: "Singapore", spent: 760.00  },
  { _id: 8, name: "Henry Zhou",  tier: "bronze", city: "Beijing",   spent: 95.00   }
]);

db.orders.insertMany([
  { orderNo: "ORD-1001", userId: 1, amount: 520.50, status: "paid",     createdAt: ISODate("2026-12-01T08:15:00Z") },
  { orderNo: "ORD-1002", userId: 1, amount: 610.00, status: "paid",     createdAt: ISODate("2026-12-05T11:30:00Z") },
  { orderNo: "ORD-1003", userId: 1, amount: 350.00, status: "paid",     createdAt: ISODate("2026-12-12T14:20:00Z") },
  { orderNo: "ORD-1004", userId: 4, amount: 720.00, status: "paid",     createdAt: ISODate("2026-12-02T09:00:00Z") },
  { orderNo: "ORD-1005", userId: 4, amount: 400.00, status: "paid",     createdAt: ISODate("2026-12-14T16:45:00Z") },
  { orderNo: "ORD-1006", userId: 2, amount: 480.00, status: "paid",     createdAt: ISODate("2026-12-03T10:10:00Z") },
  { orderNo: "ORD-1007", userId: 2, amount: 440.00, status: "paid",     createdAt: ISODate("2026-12-15T12:00:00Z") },
  { orderNo: "ORD-1008", userId: 2, amount: 150.00, status: "refunded", createdAt: ISODate("2026-12-16T09:30:00Z") },
  { orderNo: "ORD-1009", userId: 7, amount: 510.00, status: "paid",     createdAt: ISODate("2026-12-04T07:45:00Z") },
  { orderNo: "ORD-1010", userId: 7, amount: 250.00, status: "paid",     createdAt: ISODate("2026-12-17T18:10:00Z") },
  { orderNo: "ORD-1011", userId: 3, amount: 395.00, status: "paid",     createdAt: ISODate("2026-12-06T13:05:00Z") },
  { orderNo: "ORD-1012", userId: 3, amount: 250.00, status: "paid",     createdAt: ISODate("2026-12-18T15:25:00Z") },
  { orderNo: "ORD-1013", userId: 5, amount: 410.00, status: "paid",     createdAt: ISODate("2026-12-09T11:00:00Z") },
  { orderNo: "ORD-1014", userId: 5, amount: 120.00, status: "pending",  createdAt: ISODate("2026-12-19T10:00:00Z") },
  { orderNo: "ORD-1015", userId: 6, amount: 185.00, status: "paid",     createdAt: ISODate("2026-12-10T16:40:00Z") },
  { orderNo: "ORD-1016", userId: 8, amount: 95.00,  status: "paid",     createdAt: ISODate("2026-12-11T08:50:00Z") }
]);

db.users.createIndex({ tier: 1, spent: -1 });
db.orders.createIndex({ userId: 1, status: 1 });

print("Seeded demo_shop: users=" + db.users.countDocuments() + ", orders=" + db.orders.countDocuments());
